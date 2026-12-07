package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"aquasim-standalone/internal/field"
	"aquasim-standalone/internal/fieldtrials"
	"aquasim-standalone/internal/fieldtrials/decoder"
	"aquasim-standalone/internal/serialdebug"
	"aquasim-standalone/internal/simulator"
)

// Browser resources are versioned with the Go service; no frontend toolchain is required.
//
//go:embed all:web
var assets embed.FS

func staticHandler(root fs.FS) http.Handler {
	files := http.FileServer(http.FS(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.WriteHeader(405)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		filename := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if filename == "" {
			filename = "index.html"
		}
		if _, e := fs.Stat(root, filename); e != nil {
			if strings.Contains(path.Base(filename), ".") {
				http.NotFound(w, r)
				return
			}
			content, e := fs.ReadFile(root, "index.html")
			if e != nil {
				http.Error(w, "Embedded web/index.html is missing", 503)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			if r.Method != "HEAD" {
				_, _ = w.Write(content)
			}
			return
		}
		if strings.HasPrefix(filename, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}
func main() {
	args := os.Args[1:]
	if len(args) == 2 && args[0] == decoder.WorkerArg {
		if err := decoder.Serve(args[1]); err != nil {
			log.Fatal(err)
		}
		return
	}
	defer fieldtrials.CloseAdapterWorkers()
	var reply *os.File
	if defaultBackground && len(args) > 0 && args[0] == "__background" {
		args = args[1:]
		reply = backgroundReplyPipe()
	}
	if err := run(args, reply); err != nil && !errors.Is(err, flag.ErrHelp) {
		if reply != nil {
			_ = json.NewEncoder(reply).Encode(startupReply{Error: err.Error()})
		}
		log.Print(err)
		os.Exit(1)
	}
}

type startupReply struct {
	Address string
	Error   string
}

func run(args []string, reply *os.File) error {
	stopping := len(args) > 0 && args[0] == "stop"
	if stopping {
		args = args[1:]
	}
	flags := flag.NewFlagSet("aquasim", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: aquasim [stop] [-listen 0.0.0.0:8080] [-simulator-home path]\nDevelopment: go run . [stop] [flags]")
		flags.PrintDefaults()
	}
	foreground := flags.Bool("foreground", !defaultBackground, "在前台运行，可按 Ctrl+C 停止")
	addr := flags.String("listen", "0.0.0.0:8080", "HTTP listen address")
	fieldDir := flags.String("field-dir", "", "自定义现场数据目录（脚本放入其 experiments/ 子目录；默认脚本目录在程序旁）")
	virtualStation := flags.String("virtual-station", "", "演示节点的 GPS 和原子钟 PTY 目录")
	var projects []string
	flags.Func("field-project", "限定可编辑的现场工程目录，可重复指定；省略时从场地试验选取 ns-3 源码工程", func(value string) error {
		dir, err := filepath.Abs(value)
		if err == nil {
			dir, err = filepath.EvalSymlinks(dir)
		}
		if err != nil {
			return err
		}
		st, err := os.Stat(dir)
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return fmt.Errorf("现场工程路径不是目录: %s", dir)
		}
		projects = append(projects, dir)
		return nil
	})
	home := flags.String("simulator-home", "", "Optional prepared native ns-3 directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("未知参数 %q；停止服务请使用 stop -listen 地址", flags.Arg(0))
	}
	if stopping {
		return stopService(*addr)
	}
	if !*foreground && reply == nil {
		return startBackground(args)
	}
	root, e := fs.Sub(assets, "web")
	if e != nil {
		return e
	}
	if _, e = fs.Stat(root, "index.html"); e != nil {
		return fmt.Errorf("web/index.html 缺失，请恢复仓库中的 web 资源后重新编译")
	}
	listener, e := net.Listen("tcp", *addr)
	if e != nil {
		return fmt.Errorf("无法启动服务: %w；如需停止已有 AquaSim 服务，请使用 stop 命令", e)
	}
	defer listener.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	manager := field.NewManager()
	defer manager.Close()
	if *virtualStation != "" {
		if err := manager.ConnectVirtualStation(*virtualStation); err != nil {
			return err
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/api/field/map/default", defaultFieldMap(fieldMapDirectory()))
	libraryRoot := filepath.Dir(fieldMapDirectory())
	if *fieldDir != "" {
		libraryRoot = *fieldDir
	}
	trials := fieldtrials.Handler(ctx, *fieldDir, filepath.Join(libraryRoot, fieldtrials.LibraryDirectory), manager.CurrentPosition, projects...)
	mux.Handle("/api/field/trials/", trials)
	mux.Handle("/api/field/", manager.Handler())
	mux.Handle("/api/serial-debug/", serialdebug.Handler(ctx))
	sim := simulator.New(*home)
	defer sim.Close()
	mux.Handle("/api/run", sim)
	mux.Handle("/api/simulator/", sim)
	mux.HandleFunc("/api/capabilities", func(w http.ResponseWriter, r *http.Request) {
		field.JSON(w, 200, map[string]any{"ok": true, "service": serviceIdentity, "runtime": "go", "fieldDevices": true, "simulator": true})
	})
	mux.Handle("/", staticHandler(root))
	server := &http.Server{Addr: *addr, Handler: field.SameOrigin(mux), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	mux.Handle("/api/service/stop", serviceStopHandler(stop))
	if reply != nil {
		if err := json.NewEncoder(reply).Encode(startupReply{Address: listener.Addr().String()}); err != nil {
			return err
		}
		reply.Close()
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		manager.Close()
		sim.Close()
		deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(deadline); err != nil {
			_ = server.Close()
		}
	}()
	fmt.Printf("AquaSim field server listening on %s (open /field for field trials)\n", listener.Addr())
	if reply == nil {
		fmt.Println("按 Ctrl+C 停止，或在另一个终端执行同一程序的 stop 命令（开发模式：go run . stop）。")
	}
	e = server.Serve(listener)
	stop()
	<-shutdownDone
	trials.Wait()
	if e != nil && e != http.ErrServerClosed {
		return e
	}
	return nil
}
