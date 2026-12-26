# framestream 画面流采样（Freefall 式变化帧，Windows 版）

Go 程序，BitBlt 抓主屏，64x36 灰度差分门控：静止零帧，变化才出 JPEG 帧落盘（带序号+时间戳）。
开关默认关：启动只监听 127.0.0.1:18765，`/start` 才采集，`/stop` 立停，不常驻偷看。
接口：`/health` 状态、`/start` `/stop`、`/frames` 帧清单、`/latest` 最新帧图片。
必须在交互桌面会话运行（计划任务 /IT）；session 0 会如实报错。
帧目录默认 D:\yanban\framestream\frames。
