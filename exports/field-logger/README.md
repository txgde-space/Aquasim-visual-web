# 湖试现场收发采集

1. 将同级 `visual-logger.zip` 中的 `visual-logger/` 解压到 ns-3 工程的 `contrib/`。
2. 检查串口 Modem 的 `txProcess` 在接收发送请求后、唤醒串口线程前调用 `NotifyTx(p)`，且公共 PHY 在这个入口触发一次 `Tx` Trace。当前湖试工作副本已经接通。其他使用原版 lake-swarm 的工作副本，可在工程根目录先运行 `git apply --check /path/to/phy-tx-trace.patch`，通过后再应用。已接入旧版串口采集的工程须先移除驱动中的旧记录调用，以便每场只有一个写入者。
3. 湖试场景使用 `VisualLogHelper`，依次设置 `SetEnabled(true)`、`SetLogScope(VisualLogScope::NODE)`、`SetLocalNodeId(nodeId)`，再调用 `Install(devices, simStop)`。重新编译场景。
4. 五台机器统一场次标识、系统时间和坐标系。Web 在场地试验配置中填写「场次标识」，通过环境变量 `AQUASIM_FIELD_DIR` 指定运行目录。命令行可用 `AQUASIM_RUN_ID=lake01` 指定共同场次。
5. 各台自己的 `node<id>.json` 同时供现场播放和事后回放。收齐五份文件后，在回放页点「导入节点日志」并多选。

记录的 `at` 为本机观测时的 Unix 毫秒，`node` 为本机协议地址，`direction` 为 tx 或 rx，`stage` 为 phy。`hex` 保存 MAC 头与协议数据。TX 对应驱动接收发送请求，RX 对应通过 CRC 且由 PHY 上交。旧版串口记录仍按其原有语义展示。基础适配器可直接展示本机收发，Swarm 五节点适配器还可解码发送者及报告。

Go 服务通过 SSE 提供新增记录。网页默认实时播放，单播和广播均在本机发送时显示扩散波纹。收包时显示本机观测和已解码的来源，并更新包里携带的位置报告。点击“延迟”可按配置滞后观看，单播记录中的下一跳 `nextHop` 或收包时解出的上一跳可用于绘制方向光带。光带时长只用于展示，日志时间取本机观测时间。关闭网页期间，运行中的 ns-3 进程继续写文件。
