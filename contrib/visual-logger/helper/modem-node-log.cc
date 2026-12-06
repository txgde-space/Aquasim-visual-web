#include "modem-node-log.h"
#include "ns3/mobility-model.h"
#include "ns3/node.h"
#include <iomanip>
#include <sstream>
#include <cmath>

#include "ns3/aqua-sim-net-device.h"
#include "ns3/aqua-sim-phy.h"
#include "ns3/aqua-sim-trailer.h"
#include "ns3/simulator.h"

#include <chrono>
#include <condition_variable>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <mutex>

#include <stdexcept>
#include <thread>
#include <vector>


namespace ns3 {
namespace {
bool Finite(Vector p) {
    return std::isfinite(p.x) && std::isfinite(p.y) && std::isfinite(p.z);
}
int64_t NowMs() {
    return std::chrono::duration_cast<std::chrono::milliseconds>(
        std::chrono::system_clock::now().time_since_epoch()).count();
}
struct Frame {
    int64_t at;
    uint16_t node;
    const char* direction;
    int64_t airtimeUs;
    Vector position;
    uint16_t nextHop;
    std::vector<uint8_t> bytes;
};

// The simulator thread copies only the MAC bytes. Formatting and flushing run
// on a worker so slow storage cannot hold up the serial PHY.
class NodeWriter {
public:
    struct CloseFile { void operator()(FILE* f) const { std::fclose(f); } };
    NodeWriter(const std::filesystem::path& path, const std::string& header)
        : file(std::fopen(path.string().c_str(), "wbx")) {
        if (!file) throw std::runtime_error("Cannot create node log: " + path.string());
        if (std::fprintf(file.get(), "%s\n", header.c_str()) < 0 || std::fflush(file.get()) != 0)
            throw std::runtime_error("Cannot write node log header");
        worker = std::thread(&NodeWriter::Write, this);
    }
    ~NodeWriter() {
        {
            std::lock_guard lock(mutex);
            closing = true;
        }
        ready.notify_one();
        worker.join();
    }

    void Record(uint16_t node, const char* direction, Ptr<Packet> packet, Time airtime) {
        const auto at = NowMs();
        AquaSimTrailer trailer;
        const auto size = packet->GetSize();
        if (size < trailer.GetSerializedSize())
            throw std::runtime_error("Modem PHY frame shorter than AquaSimTrailer");
        uint16_t nextHop = 0;
        if (direction[0] == 't') {
            packet->PeekTrailer(trailer);
            const auto address = trailer.GetNextHop();
            if (address != AquaSimAddress::GetBroadcast()) nextHop = address.GetAsInt();
        }
        Frame frame{at, node, direction, airtime.GetMicroSeconds(), {}, nextHop, std::vector<uint8_t>(size - trailer.GetSerializedSize())};
        if (!frame.bytes.empty()) packet->CopyData(frame.bytes.data(), frame.bytes.size());
        Enqueue(std::move(frame));
    }

    void Position(int64_t at, Vector position) {
        Enqueue(Frame{at, 0, nullptr, 0, position, 0, {}});
    }

private:
    void Enqueue(Frame frame) {
        {
            std::lock_guard lock(mutex);
            if (queue.size() >= 256) { ++lost; return; }
            queue.push_back(std::move(frame));
        }
        ready.notify_one();
    }

    void Write() {
        bool first = true;
        for (;;) {
            std::unique_lock lock(mutex);
            ready.wait(lock, [this] { return closing || !queue.empty(); });
            if (queue.empty()) {
                std::fprintf(file.get(), "],\"finished\":%lld,\"captureLost\":%llu}\n",
                             static_cast<long long>(NowMs()), lost);
                if (std::fflush(file.get()) || std::ferror(file.get())) std::perror("node log write");
                return;
            }
            auto frame = std::move(queue.front());
            queue.pop_front();
            const auto dropped = lost;
            if (frame.direction) lost = 0;
            lock.unlock();

            const char* separator = first ? "" : ",";
            first = false;
            if (!frame.direction) {
                const auto p = frame.position;
                if (std::fprintf(file.get(), "%s{\"at\":%lld,\"position\":[%.17g,%.17g,%.17g]}\n",
                    separator, static_cast<long long>(frame.at), p.x, p.y, p.z) < 0 || std::fflush(file.get()))
                    std::perror("node position write");
                continue;
            }
            constexpr char digits[] = "0123456789abcdef";
            std::string hex;
            hex.reserve(frame.bytes.size() * 2);
            for (auto byte : frame.bytes) {
                hex.push_back(digits[byte >> 4]);
                hex.push_back(digits[byte & 15]);
            }
            const std::string destination = frame.nextHop
                ? ",\"nextHop\":" + std::to_string(frame.nextHop) : "";
            if (std::fprintf(file.get(),
                    "%s{\"at\":%lld,\"node\":%u,\"direction\":\"%s\",\"stage\":\"phy\","
                    "\"result\":\"ok\",\"hex\":\"%s\",\"captureLost\":%llu,\"airtimeUs\":%lld%s}\n",
                    separator, static_cast<long long>(frame.at), unsigned(frame.node), frame.direction,
                    hex.c_str(), dropped, static_cast<long long>(frame.airtimeUs), destination.c_str()) < 0 || std::fflush(file.get()) != 0)
                std::perror("field stream write");
        }
    }
    std::unique_ptr<FILE, CloseFile> file;
    std::mutex mutex;
    std::condition_variable ready;
    std::deque<Frame> queue;
    unsigned long long lost = 0;
    bool closing = false;
    std::thread worker;
};

void Observe(std::shared_ptr<NodeWriter> writer, uint16_t node, const char* direction,
             Ptr<AquaSimPhy> phy, Ptr<Packet> packet, double) {
    writer->Record(node, direction, packet, phy->calcTxTime(packet));
}
struct Track {
    std::shared_ptr<NodeWriter> writer;
    Ptr<MobilityModel> mobility;
    Vector last;
    Time stop;
    int64_t sampledAt, writtenAt;
    EventId pending;
    void Sample() {
        const auto position = mobility->GetPosition();
        const auto at = NowMs();
        if (Finite(position) && position != last) {
            if (sampledAt > writtenAt) writer->Position(sampledAt, last);
            writer->Position(at, position);
            writtenAt = at;
            last = position;
        }
        sampledAt = at;
        if (Simulator::Now() < stop)
            pending = Simulator::Schedule(std::min(Seconds(1), stop - Simulator::Now()), &Track::Sample, this);
    }
};
} // namespace

std::function<void()> OpenModemNodeLog(Ptr<AquaSimNetDevice> device, uint16_t owner,
    const std::filesystem::path& directory, const std::string& runIdJson,
    const std::string& nameJson, const std::string& modelJson, Time stop) {
    auto mobility = device->GetNode()->GetObject<MobilityModel>();
    if (!mobility) throw std::runtime_error("Field node needs a MobilityModel");
    const auto p = mobility->GetPosition();
    if (!Finite(p)) throw std::runtime_error("Invalid field node position");
    const auto start = NowMs();
    std::ostringstream header;
    header << std::setprecision(17)
           << "{\"meta\":{\"schema\":\"uan-vis-field-node/v1\",\"node_id\":" << owner
           << ",\"run_id\":" << runIdJson
           << ",\"started\":" << start << "},\"nodes\":[{\"node_id\":" << owner
           << ",\"name\":" << nameJson
           << ",\"modelType\":" << modelJson
           << ",\"x\":" << p.x << ",\"y\":" << p.y << ",\"z\":" << p.z << "}],\"events\":[";
    auto writer = std::make_shared<NodeWriter>(directory / ("node" + std::to_string(owner) + ".json"), header.str());
    const auto phy = device->GetPhy();
    auto tx = MakeBoundCallback(&Observe, writer, owner, "tx", phy);
    auto rx = MakeBoundCallback(&Observe, writer, owner, "rx", phy);
    if (!phy->TraceConnectWithoutContext("Tx", tx)) throw std::runtime_error("Missing modem Tx");
    if (!phy->TraceConnectWithoutContext("Rx", rx)) {
        phy->TraceDisconnectWithoutContext("Tx", tx);
        throw std::runtime_error("Missing modem Rx");
    }
    auto track = std::make_shared<Track>(Track{writer, mobility, p, stop, start, start, {}});
    track->Sample();
    return [phy, tx, rx, track] {
        track->pending.Cancel();
        phy->TraceDisconnectWithoutContext("Tx", tx);
        phy->TraceDisconnectWithoutContext("Rx", rx);
    };
}
} // namespace ns3
