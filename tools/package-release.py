"""Build and independently unpack the x64 Windows installer; never read a user's profile."""
import argparse,hashlib,json,os,shutil,subprocess,tempfile,tomllib
from pathlib import Path
root=Path(__file__).resolve().parents[1]
args=argparse.ArgumentParser()
args.add_argument("--output",type=Path,help="stage and verify a separate candidate without replacing the release")
args.add_argument("--legacy",type=Path,default=root/"package",help="directory containing runtime/ from the Windows distribution")
args.add_argument("--compiler",type=Path,default=Path("ISCC.exe"))
args.add_argument("--extract",type=Path,default=Path("innounp.exe"))
opt=args.parse_args()
opt.legacy=opt.legacy.resolve()
target="x86_64-pc-windows-msvc"
target_dir=(root/(os.environ.get("CARGO_TARGET_DIR") or "target")).resolve()
binary=target_dir/target/"release"/"RainNative.exe"
# Use the same CRT for native dependencies and the application, not host build scripts.
flags=os.environ.get("CARGO_ENCODED_RUSTFLAGS")
if flags is None:
    flags="\x1f".join(os.environ.get("RUSTFLAGS","").split())
os.environ["CARGO_ENCODED_RUSTFLAGS"]=(flags or f"--remap-path-prefix={root}=rain")+"\x1f-Ctarget-feature=+crt-static"
v=tomllib.loads((root/"Cargo.toml").read_text(encoding="utf-8"))["package"]["version"]
dest=opt.output.resolve() if opt.output else root/"output"/f"Rain-{v}"
def run(*cmd,cwd=root):
    r=subprocess.run([str(x) for x in cmd],cwd=cwd,creationflags=subprocess.CREATE_NO_WINDOW,capture_output=True)
    if r.returncode:
        raise RuntimeError((cmd[0],r.returncode,r.stdout[-900:],r.stderr[-900:]))
def sha(p):
    with p.open("rb") as f:return hashlib.file_digest(f,"sha256").hexdigest()
def hashes(p):
    return {str(x.relative_to(p).as_posix()):sha(x) for x in sorted(p.rglob("*")) if x.is_file()}
runtime_files=("sing-box.exe","xray.exe","geosite.dat","geoip.dat","libcronet.dll","wintun.dll")
payload=json.loads((root/"installer/payload.json").read_bytes())
for name in runtime_files:
    path=opt.legacy/"runtime"/name
    if not path.is_file() or sha(path)!=payload[f"runtime/{name}"]:
        raise SystemExit(f"Runtime does not match installer/payload.json: {path}")
dest.mkdir(parents=True,exist_ok=True)
with tempfile.TemporaryDirectory(dir=dest,prefix="build-") as tmp:
    # A clean Windows installation may lack the separately installed VC runtime.
    # Build the actual application with the MSVC runtime linked into the binary.
    run("cargo","build","--release","--offline","--locked","--target",target,"--target-dir",target_dir,"--bin","RainNative")
    if b'vcruntime140.dll' in binary.read_bytes().lower():
        raise RuntimeError('Application still requires a separately installed VC runtime')
    stage=Path(tmp)/"app"
    runtime=stage/"runtime"
    runtime.mkdir(parents=True)
    shutil.copy2(binary,stage/"Rain.exe")
    shutil.copy2(root/"assets/Rain.ico",stage/"Rain.ico")
    for name in runtime_files:
        shutil.copy2(opt.legacy/"runtime"/name,runtime/name)

    run(stage/"Rain.exe","--prepare-rules",cwd=stage)
    (stage/"Rain.installed").write_text(v+"\n")
    (stage/"README.md").write_text(f"""# Rain {v} · Windows x64

安装前先从托盘退出 Rain。首次启动会读取同一 Windows 用户原有的 Rain 0.3.1 配置，
新配置位于 %APPDATA%\\Rain\\native，旧文件保留供回退使用。修改只保存到新版。

## 连接与分流

系统代理和 TUN 可分别开关。两项都关时，仅使用 Rain 本地端口的应用会经过 Rain。
使用 TUN 需要管理员权限。有 IPv6 默认路由时，TUN 同时接管 IPv4 和 IPv6。
若提示接管异常，请检查系统设置或其他代理程序。切换线路后，原有连接会继续使用原内核。
在「设置 → 分流规则」输入域名或 IP 可以查看预计路径。自定义仅匹配完整域名，使用「立即重连」可应用改动。

有些应用会沿用开启 TUN 前的旧地址。对 Steam 社区等已验证的站点和规则分流中指定代理的域名，TUN 识别到相同的 TLS 主机名后，会将公网 TCP 443 连接交给节点按域名连接。

## Steam

首页数字只表示站点首响应。点服务连通性右侧箭头，再选「Steam 诊断」。
手动检查商店、社区动态与图片、登录页资源、客户端连接和小文件校验。结果保留两分钟。
社区图片最多取样四张，读取的图片内容合计不超过 2 MiB。图片偏慢时可换节点后刷新。
部分端口不通或资源慢时，可换节点重测。图片取样速度和更新小文件速度不能代表完整游戏的下载速度。

## 内核

Rain 会在连接稳定后检查内核版本，也可在设置里手动检查。
更新使用当前连接，断开时临时使用所选节点。
更新包校验后等待目标内核空闲。TUN 使用 sing-box。原有连接未结束时会显示数量。
关闭相关连接后可以继续安装，也可手动断开 Rain。退出软件请从托盘右键菜单操作。
点击出口地址可重新检测。订阅更新记录最多保留 50 条。
""",encoding="utf-8")
    licenses=stage/"licenses"
    licenses.mkdir()
    for name in ("Wintun-License.txt","Chromium-BSD-3-Clause.txt","Xray-MPL-2.0.txt","sing-box-GPL-3.0.txt","Go-BSD.txt","GPL-3.0.txt"):
        shutil.copy2(root/"licenses"/name,licenses/name)
    shutil.copy2(root/"LICENSE-liquid-glass.txt",licenses/"LICENSE-liquid-glass.txt")
    shutil.copy2(root/"LICENSE-flags.txt",licenses/"LICENSE-flags.txt")
    (stage/"BUILD.json").write_text(json.dumps(dict(version=v,platform="windows-x64",files=hashes(stage)),indent=2))
    run(opt.compiler,"/Q",f"/DRainSource={stage}",f"/O{tmp}",root/"installer/Rain.iss")
    exe=Path(tmp)/f"Rain-setup-{v}.exe"
    verify=Path(tmp)/"verify"
    run(opt.extract,"-x","-b","-q",f"-d{verify}",exe)
    expected=hashes(stage)
    unpacked=verify/"{app}"
    actual=hashes(unpacked)
    if expected!=actual:
        raise ValueError([k for k in set(expected)|set(actual) if expected.get(k)!=actual.get(k)])
    isolated=(dest/"unpacked" if opt.output else root/"evidence"/(f"rain-{v}-installed-"+sha(exe)[:10]))
    if not isolated.exists():
        shutil.copytree(unpacked,isolated)
    if hashes(isolated)!=expected:
        raise ValueError("Output directory contains a different unpacked build. Use a fresh --output directory.")
    print("unpacked:",isolated)
    final=dest/exe.name
    exe.replace(final)
    digest=sha(final)
    final.with_suffix(".exe.sha256").write_text(f"{digest}  {exe.name}\n",encoding="ascii")
    (dest/"verified-files.json").write_text(json.dumps(actual,indent=2))
    print(f"verified {len(expected)} files, {final.name} {digest}")
