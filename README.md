# Rain Windows 0.3.1

Windows x64 原生代理客户端。此版本沿用 Rain Go v53 的功能，统一正式版号，提供可供客户端自动识别的应用更新包。

[官网下载](https://rain.xiaosaik.top/) · [GitHub 发布和校验值](https://github.com/lubenwei-lian/neo/releases/tag/v0.3.1)

- 初次安装：退出正在运行的 Rain 后使用 `Rain-setup-0.3.1.exe`。安装器包含客户端、运行内核、地理数据及许可证。
- 已使用 Go 版：在设置中检查应用更新。客户端使用 `Rain-Go-0.3.1-windows-amd64.zip`，独立更新的内核与规则库不随应用内升级覆盖。
- 原始 v53 的软件内版本是 `0.2.1-rc.7`，可在 [历史归档](https://github.com/lubenwei-lian/neo/releases/tag/rain-go-v53) 查阅。

## 从源码构建

使用 Windows x64、Go 1.26.11。首次构建需要下载 go.mod 声明的模块。本目录包含定制 Ebitengine、typesetting、着色器和 Windows 图标资源。

```powershell
$env:CGO_ENABLED='0'
$env:GOAMD64='v1'
go build -buildvcs=false -trimpath -ldflags '-H=windowsgui -s -w' -o .\dist\Rain.exe ./cmd/rain
Get-FileHash .\dist\Rain.exe -Algorithm SHA256
```

对照 `installer/BUILD.json` 的 `executable_sha256` 验证结果。运行时需要原发行包的 `runtime`、`licenses` 和 `Rain.ico`，放在主程序旁。重建安装包时按 `installer/PAYLOAD.sha256` 准备 `package`，使用 Inno Setup 6 编译 `installer/Rain.iss`。第三方许可见 `licenses/` 和 `third_party/`。
