# R14 四组短窗口配对实验

先按 [构建说明](../replay/README.md) 生成三套二进制，再完成 [到达率校准](../scouting/README.md)。实验使用本机回环、临时数据库、测试网关和合成上游。不要在生产或与其他重负载共享的机器上运行。

```sh
D=scripts/relay-conformance
python3 -B "$D/study/suite.py" --calibration "$A/ladder" --build "$A/build" --pg-bin "$P" --out "$A/short" --seal
python3 -B "$D/study/suite.py" --calibration "$A/ladder" --build "$A/build" --pg-bin "$P" --out "$A/short" --execute all
python3 -B "$D/study/suite.py" --calibration "$A/ladder" --out "$A/short" --verify
```

- `--seal` 先复算每一档校准，缺一场景或没有共同可持续速率即停止。四组一并登记，固定对照提交、依赖、网关线程数、内存、代理、注入器、场景、预热、故障和运行顺序。显示总注入量和预热加注入的理论时长，实际还需排空、启动、压缩与复算时间。
- 默认和调优分别使用单、双实例，按 `default-1`、`tuned-1`、`default-2`、`tuned-2` 顺序执行。可用单个组名替换 `all`。只允许启动尚未写入任何轮次的新组。中断后保留所有样本，未完成的组不能作结论。
- 每组 5 场景 × 2 阶段 × 20 轮 × 3 构建 × 1000 个计时请求，每个场景首次进入时每构建预热 60 秒。采用校准值的 60% 与 110% 开环注入。三构建轮换，拒绝、失败、迟到均保留。每组单独调用原门禁，不跨组合并样本，不删除离群轮次。`--execute all` 写出四份报告后另存 `review.json`。
- 每组结果先从原始归档离线复核，再报告判定。保留违反保护条件的观察。退出 0 表示所执行组满足原短窗门槛，2 表示数据不足，1 可能是未达标或执行异常，需要检查原始记录。`review.json` 中的 `missing` 是缺失观测的构建窗口数。短窗口共享宿主且进程常驻，无法据此断言专机性能、独立长窗或 24/72 小时稳定性。
