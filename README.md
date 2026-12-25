# Rain

Windows x64 代理客户端。用 Rust 和 Vulkan 绘制原生界面，内置 Xray 和 sing-box，Mihomo 可按需下载。

**[下载 Rain 0.3.2 安装包](https://github.com/iiheea/neo/releases/download/v0.3.2/Rain-setup-0.3.2.exe)** · [版本说明](https://github.com/iiheea/neo/releases/tag/v0.3.2) · [SHA-256 校验值](https://github.com/iiheea/neo/releases/download/v0.3.2/SHA256SUMS.txt)

![Rain Windows 0.3.2 概览](docs/overview.webp)

## 开始使用

1. 安装后，在 **订阅 → 添加订阅** 输入自己的订阅地址，或在 **节点 → 导入节点** 添加节点。软件不提供线路。
2. 选择节点。在概览中按需打开 **系统代理** 或 **TUN 模式**，再点 **连接**。两项都关闭时，仍可通过本地 HTTP 和 SOCKS 端口使用。TUN 需要管理员权限。
3. 断开连接会释放网络接管，保留开关选择。若关闭窗口后程序仍在托盘运行，右键 Rain 图标选择 **退出软件**。

## 从旧版升级

从 [0.3.1 Go 版](https://github.com/iiheea/neo/releases/tag/v0.3.1) 首次升级，请从托盘退出旧版，运行上方安装包覆盖安装。旧版的应用内更新只识别 Go 格式的压缩包。更早的 [0.3.0 源码](https://github.com/iiheea/neo/tree/v0.3.0) 仍保留在历史标签中。

首次启动时，如果新版没有配置，安装版会读取同一 Windows 用户在 `%APPDATA%\Rain` 下的旧配置，并保存到 `native\rain-rust.json`。旧文件保留，之后的修改只写入新版。后续更新可在 **设置 → 关于 → 软件更新** 中检查。

## 主要变化

- **节点**：按订阅分组、检测出口、按延迟实时排序。默认网页测速跳过首次建连，取同一连接后续响应时间的中位数；服务连通性另外显示是否可达。
- **订阅**：支持多种分享链接和结构化订阅。服务商提供的配额与本地近 30 天用量分开显示；悬停柱状图可查看日期和当天总量。
- **连接**：切换节点前先验证目标。退出时先释放 TUN 桥接，再恢复系统代理并复查；保留其他应用新写入的代理设置。
- **界面**：暗色玻璃、内置及自选壁纸、可调模糊和通透度。运行日志合并重复报告，保留最近 20 条。

**已知问题**：部分网络下，TUN 启动时的网卡、DNS 或 HTTPS 验证可能超时。此版修复了退出时代理设置偶发残留的问题，启动超时仍在排查。

## 构建与测试

Windows x64、支持 Vulkan 的显卡及驱动、Rust MSVC 工具链（本版使用 1.98.0）、Visual Studio C++ 构建工具和 Windows SDK。依赖版本由 `Cargo.lock` 固定。

```powershell
cargo build --release --locked
```

生成 `target\release\RainNative.exe`。程序从同级 `runtime` 目录加载内核和规则。开发版可使用 `--data-dir <独立目录>` 指定测试配置。

测试和重建安装包前，请把对应正式安装包中的原始 `runtime` 放在 `package\runtime`，校验值见 [安装文件清单](installer/payload.json)。默认测试包含本机回环代理和 Vulkan 渲染，需要把这些文件复制到测试程序旁：

```powershell
New-Item -ItemType Directory -Force .\target\release\deps\runtime
Copy-Item .\package\runtime\* .\target\release\deps\runtime\ -Recurse -Force
cargo test --release --locked
```

打包另需 Python 3.11+、带简体中文语言文件的 Inno Setup 6 和 innounp。先缓存 Cargo 依赖，再运行：

```powershell
cargo fetch --locked --target x86_64-pc-windows-msvc
python tools/package-release.py --compiler "C:\Tools\Inno Setup 6\ISCC.exe" --extract "C:\Tools\innounp.exe"
```

脚本离线构建、校验内核、编译安装器并解包比对。产物在 `output\Rain-0.3.2`。首次运行时需按本机位置调整工具路径。

[项目许可](LICENSE) · [第三方组件与许可](NOTICE)
