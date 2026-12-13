# Rain Windows · Go v53

Windows x64 客户端源码归档，对应 `Rain-Setup-v53-x64.exe`，应用内版本 `0.2.1-rc.7`，构建标记 `tun-phantom-20261213-v53`。安装包与校验文件见 [GitHub Release](https://github.com/lubenwei-lian/neo/releases/tag/rain-go-v53)。

## 构建客户端

在 Windows x64 使用 Go 1.26.11，进入本目录运行 PowerShell。首次构建需要能获取 `go.mod` 引用的外部模块。定制 Ebitengine、typesetting、Vulkan 着色器及图标对象已随源码提供。

```powershell
$env:CGO_ENABLED='0'
$env:GOAMD64='v1'
go build -buildvcs=false -trimpath -ldflags '-H=windowsgui -s -w' -o .\dist\Rain.exe ./cmd/rain
Get-FileHash .\dist\Rain.exe -Algorithm SHA256
```

上述不写入 Git 版本信息的构建 SHA-256 为 `1987788bab88e3b5248bf7082f5ba0b3efe6537c262dfbce17cc3fb0c1bb8e8b`。

原包的 `Rain.exe` 写入了构建当天的本地 Git 信息（`6821b6a856280d87eac59f670194631fb5840892`，存在未提交变动）。保留当时 Git 信息复编后，主程序 SHA-256 与原包相同：`28085e84bf7e17790a0e94c49270d85a77b7eadd2d682cb99216cb728970bbb8`。本归档独立提交，不依赖原开发仓库历史。

## 运行与安装

客户端调用单独的 Xray 和 sing-box 进程。运行时文件及上游许可随原安装包提供；可将原包的 `runtime`、`licenses` 和 `Rain.ico` 放到自编译的程序旁。`installer/PAYLOAD.sha256` 列出原安装包内的 35 个文件，`installer/BUILD.json` 为随包构建记录。原包根目录的旧 README 沿用了更早的候选说明，请以该构建记录为准。

`installer/Rain.iss` 为当时的 Inno Setup 配方，将输入输出路径改为仓库相对路径；重新打包时先按清单准备 `package` 目录。使用原版安装器可直接核对发行文件哈希。第三方许可及出处见 `licenses/` 和 `third_party/`。本归档不含个人订阅、运行记录及本机专用诊断环境。
