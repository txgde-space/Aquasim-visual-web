#!/usr/bin/env python3
"""Run five Swarm or TDMA lake nodes with Linux PTYs and a field web server."""
import argparse
from contextlib import ExitStack
from datetime import datetime, timezone
import heapq
import json
import math
import os
from pathlib import Path
import pty
import re
import selectors
import signal
import subprocess
import sys
import tempfile
import termios
import time
import tty

ROOT = Path(__file__).resolve().parent.parent
NODES = range(1, 6)
LAT = 32.744391
# Keep N3 at the requested reservoir fix. X increases eastward by 1 km.
east_per_degree = (math.pi / 180 * 6378137 * math.cos(math.radians(LAT))
                   / math.sqrt(1 - 0.00669437999014 * math.sin(math.radians(LAT)) ** 2))
WEST = 111.583063 - 2000 / east_per_degree


def port(stack):
    master, slave = pty.openpty()
    stack.callback(os.close, master)
    stack.callback(os.close, slave)
    tty.setraw(slave)
    return master, slave, os.ttyname(slave)


def stop(process):
    if process.poll() is None:
        process.terminate()
        try:
            process.wait(5)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()


def nmea(body):
    checksum = 0
    for byte in body.encode('ascii'):
        checksum ^= byte
    return f'${body}*{checksum:02X}\r\n'.encode('ascii')


def gps_fix(node, now):
    lon = WEST + (node - 1) * 1000 / east_per_degree
    pos = f'{int(LAT):02}{(LAT%1)*60:08.5f},N,{int(lon):03}{(lon%1)*60:08.5f},E'
    utc = now.strftime('%H%M%S.00')
    return (nmea(f'GPRMC,{utc},A,{pos},0.0,,{now:%d%m%y},,,A')
            + nmea(f'GPGGA,{utc},{pos},1,,,,M,,M,,'))


def read_lines(key):
    buf = key.data
    buf.extend(os.read(key.fd, 65536))
    while b'\n' in buf:
        line, _, rest = buf.partition(b'\n')
        buf[:] = rest
        yield line.rstrip(b'\r')
    if len(buf) > 131072:
        buf.clear()


def write_demo_profile(library, observer, ns3, protocol):
    library.mkdir(mode=0o700, parents=True, exist_ok=True)
    tdma = protocol == 'tdma'
    stem = f'virtual-tdma-n{observer}' if tdma else f'virtual-lake-n{observer}'
    if not any((library / (stem + ext)).exists() for ext in ('.sh', '.json')):
        library = library / stem
        library.mkdir(mode=0o700, exist_ok=True)
    script = library / (stem + '.sh')
    if not script.exists():
        command = 'run-tdma' if tdma else 'run'
        script.write_text(f'#!/bin/sh\nexec "$LAKE_PYTHON" "$LAKE_DRIVER" {command} "$@"\n')
    config = script.with_suffix('.json')
    if not config.exists():
        doc = json.loads((ROOT / 'internal/fieldtrials/swarm-five.json').read_text())
        doc['fieldTrial'].update(name=f'五节点湖试 · 虚拟设备 N{observer}', observerNodeId=observer,
                                 ns3Root=str(ns3), launchScript='./' + script.name,
                                 launchArgs=['${duration}'], parameters=[dict(key='duration',label='运行秒数',value='120')],
                                 configFiles=[], originMode='manual', origin=dict(latitude=LAT,longitude=WEST))
        if tdma:
            trial = doc['fieldTrial']
            trial.update(name=f'TDMA 五节点湖试 · 虚拟设备 N{observer}', adapter='tdma-lake-v1')
            for key, label, default in [('slotLen', '时隙长度（0s 自动）', '0s'),
                                        ('guardTime', '时隙保护时间', '300ms'),
                                        ('updateInterval', '协同信息更新间隔', '60s')]:
                trial['parameters'].append(dict(key=key, label=label, value=default))
                trial['launchArgs'].append('--'+key+'=${'+key+'}')
        config.write_text(json.dumps(doc, ensure_ascii=False, indent=2) + '\n')


def serve(args):
    ns3 = args.ns3_root.resolve()
    station = args.observer
    data = args.field_dir.resolve()/f'N{station}'
    available = [protocol for protocol in ('swarm', 'tdma') if executable(ns3, protocol)]
    if not available:
        raise SystemExit(f'请先在 {ns3} 构建 swarm-lake-5 或 tdma-lake-5（default）')
    for protocol in available:
        write_demo_profile(data/'experiments', station, ns3, protocol)
    with ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix='aquasim-virtual-')))
        poll = stack.enter_context(selectors.DefaultSelector())
        gps, clocks = {}, {}
        for node in NODES:
            directory = root/f'N{node}'
            directory.mkdir()
            gps[node] = port(stack)
            clock, _, clock_path = port(stack)
            (directory/'gps').symlink_to(gps[node][2])
            (directory/'clock').symlink_to(clock_path)
            poll.register(clock, selectors.EVENT_READ, bytearray())
            clocks[clock] = time.time() - time.monotonic()
            print(f'N{node}  GPS {gps[node][2]}  原子钟 {clock_path}', flush=True)
        env = dict(os.environ, LAKE_PYTHON=sys.executable, LAKE_DRIVER=str(Path(__file__).resolve()),
                   LAKE_STATIONS=str(root), LAKE_OBSERVER=str(station))
        web = subprocess.Popen([args.web.resolve(), '-foreground', '-listen', f'127.0.0.1:{args.port}',
                                '-field-dir',data,'-virtual-station',root/f'N{station}'],env=env)
        stack.callback(stop, web)
        deadline = time.monotonic()
        while web.poll() is None:
            for key, _ in poll.select(max(0, deadline-time.monotonic())):
                for cmd in read_lines(key):
                    if cmd == b'!T?':
                        stamp = int(clocks[key.fd] + time.monotonic())
                        os.write(key.fd, f'{stamp}\r\n'.encode())
                    elif re.fullmatch(rb'!TA[0-9]{1,12}', cmd):
                        clocks[key.fd] = int(cmd[3:]) - time.monotonic()
            if time.monotonic() >= deadline:
                now = datetime.now(timezone.utc)
                for node, (master, slave, _) in gps.items():
                    termios.tcflush(slave, termios.TCIFLUSH)
                    os.write(master, gps_fix(node, now))
                deadline = time.monotonic() + 1
        return web.returncode


def executable(root, protocol):
    scene = f'{protocol}-lake-5'
    directory = 'field_test' if protocol == 'swarm' else scene
    matches = [path for path in (root/'build/scratch'/directory).glob(f'*-{scene}-default')
               if path.is_file() and os.access(path, os.X_OK)]
    if len(matches) > 1:
        raise SystemExit(f'在 {root} 找到多个 {scene} 可执行文件')
    return next(iter(matches), None)


def run(args):
    if args.duration <= 4:
        raise SystemExit('运行时间应大于首轮延迟 4 秒')
    tdma = args.command == 'run-tdma'
    protocol = 'tdma' if tdma else 'swarm'
    scene = executable(Path.cwd(), protocol)
    if not scene:
        raise SystemExit(f'请先在 {Path.cwd()} 构建 {protocol}-lake-5（default）')
    options = ['--nodeConfig=node.conf','--initialRoundDelay=4s',f'--simStop={args.duration}s']
    if tdma:
        start = datetime.fromtimestamp(math.ceil(time.time()) + 3)
        options.extend([f'--slotLen={args.slotLen}',f'--guardTime={args.guardTime}',
                        f'--updateInterval={args.updateInterval}',f'--startAt={start:%Y-%m-%dT%H:%M:%S}'])
    observer = int(os.environ['LAKE_OBSERVER'])
    sensors = Path(os.environ['LAKE_STATIONS'])
    # Run-specific modem PTYs prevent traffic queued in an old run entering a new one.
    run_dir = Path(os.environ['AQUASIM_FIELD_DIR'])
    with ExitStack() as stack:
        poll = stack.enter_context(selectors.DefaultSelector())
        masters, owners, jobs, pending = {}, {}, [], []
        for node in NODES:
            node_dir = run_dir/f'N{node}'
            node_dir.mkdir()
            master, _, device = port(stack)
            masters[node] = master
            owners[master] = node
            poll.register(master, selectors.EVENT_READ, bytearray())
            config = (f'currentNodeId {node}\ndevName {device}\ntransRange 1200\n'
                      + ('' if tdma else 'topology chain\nupdateInterval 120s\n')
                      + ''.join(f'{n} {(n-1)*1000} 0 0\n' for n in NODES))
            (node_dir/'node.conf').write_text(config)
            env = dict(os.environ)
            # Each station has a local journal; only the observer feeds the live Web view.
            env['AQUASIM_RUN_ID'] = env.get('AQUASIM_RUN_ID') or run_dir.name
            env['AQUASIM_FIELD_DIR'] = str(run_dir if node == observer else node_dir)
            out = None if node == observer else stack.enter_context((node_dir/'stdout.log').open('wb'))
            job = subprocess.Popen([scene,*options],cwd=node_dir,env=env,stdout=out,
                                   stderr=subprocess.STDOUT)
            jobs.append(job)
            stack.callback(stop, job)
            station = sensors/f'N{node}'
            print(f'N{node}  GPS {os.readlink(station/"gps")}  原子钟 {os.readlink(station/"clock")}  声通机 {device}',flush=True)
        while any(job.poll() is None for job in jobs):
            for key, _ in poll.select(.05):
                for line in read_lines(key):
                    match = re.fullmatch(rb'\$ACZF,H,[^*\r\n]*,((?:[0-9A-Fa-f]{2})+)\*hh',line)
                    if not match:
                        continue
                    payload = match[1]
                    blocks = (len(payload)//2 + 9)//10
                    due = time.monotonic() + 4 + .8*blocks + 1000/1500
                    source = owners[key.fd]
                    for dest in (source-1, source+1):
                        if dest in masters:
                            heapq.heappush(pending,(due,dest,b'$AZCX,0,0,0,0,0,'+payload+b'*hh\r\n'))
            while pending and pending[0][0] <= time.monotonic():
                _, dest, wire = heapq.heappop(pending)
                os.write(masters[dest],wire)
            for node, job in enumerate(jobs, 1):
                if job.poll() not in (None,0):
                    raise SystemExit(f'N{node} 退出，状态 {job.returncode}')
        if any(job.returncode for job in jobs):
            raise SystemExit('湖试进程异常退出')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest='command',required=True)
    server = sub.add_parser('serve')
    server.add_argument('--web', type=Path, default=ROOT/'out/aquasim-n100-linux-amd64')
    server.add_argument('--ns3-root', type=Path, required=True)
    server.add_argument('--observer', type=int, choices=NODES, default=3)
    server.add_argument('--field-dir', type=Path, default=ROOT/'out/virtual-lake')
    server.add_argument('--port', type=int, default=18085)
    sub.add_parser('run').add_argument('duration',type=int)
    tdma = sub.add_parser('run-tdma')
    tdma.add_argument('duration',type=int)
    tdma.add_argument('--slotLen', default='0s')
    tdma.add_argument('--guardTime', default='300ms')
    tdma.add_argument('--updateInterval', default='60s')
    args = parser.parse_args()
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    try:
        sys.exit(serve(args) if args.command == 'serve' else run(args))
    except KeyboardInterrupt:
        pass
