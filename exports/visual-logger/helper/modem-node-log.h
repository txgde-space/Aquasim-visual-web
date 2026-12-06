#pragma once
#include "ns3/aqua-sim-net-device.h"
#include <filesystem>
#include <functional>

namespace ns3 {
// Internal writer used by NODE for a serial PHY. The returned callback drains
// the worker and closes the JSON snapshot before Simulator::Destroy returns.
std::function<void()> OpenModemNodeLog(Ptr<AquaSimNetDevice> device, uint16_t owner,
    const std::filesystem::path& directory, const std::string& runIdJson,
    const std::string& nameJson, const std::string& modelJson, Time stop);
}
