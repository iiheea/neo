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
if "RUSTFLAGS" not in os.environ and "CARGO_ENCODED_RUSTFLAGS" not in os.environ:
    os.environ["CARGO_ENCODED_RUSTFLAGS"]=f"--remap-path-prefix={root}=rain"
v=tomllib.loads((root/"Cargo.toml").read_text())["package"]["version"]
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
        raise SystemExit(f"Expected the original Rain {v} runtime file: {path}")
dest.mkdir(parents=True,exist_ok=True)
with tempfile.TemporaryDirectory(dir=dest,prefix="build-") as tmp:
    # A clean Windows installation may lack the separately installed VC runtime.
    # Build the actual application with the MSVC runtime linked into the binary.
    run('cargo','rustc','--release','--offline','--locked','--bin','RainNative','--','-C','target-feature=+crt-static')
    if b'vcruntime140.dll' in (root/'target/release/RainNative.exe').read_bytes().lower():
        raise RuntimeError('Application still requires a separately installed VC runtime')
    stage=Path(tmp)/"app"
    runtime=stage/"runtime"
    runtime.mkdir(parents=True)
    shutil.copy2(root/"target/release/RainNative.exe",stage/"Rain.exe")
    shutil.copy2(root/"assets/Rain.ico",stage/"Rain.ico")
    for name in runtime_files:
        shutil.copy2(opt.legacy/"runtime"/name,runtime/name)

    run(stage/"Rain.exe","--prepare-rules",cwd=stage)
    (stage/"Rain.installed").write_text(v+"\n")
    (stage/"README.md").write_text(f"""# Rain {v} · Windows x64

安装前先从托盘退出 Rain。首次启动会读取同一 Windows 用户原有的 Rain 0.3.1 配置，
新配置位于 %APPDATA%\\Rain\\native，旧文件保留供回退使用。修改只保存到新版。
本地端口、系统代理与 TUN 独立；使用 TUN 需要以管理员身份启动。
Xray、sing-box 随附，Mihomo 按需下载。退出软件请用托盘右键菜单。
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
    isolated=root/"evidence"/("migration032-installed-"+sha(exe)[:10])
    if not isolated.exists():
        shutil.copytree(unpacked,isolated)
    print("unpacked:",isolated)
    final=dest/exe.name
    exe.replace(final)
    digest=sha(final)
    final.with_suffix(".exe.sha256").write_text(f"{digest}  {exe.name}\n",encoding="ascii")
    (dest/"verified-files.json").write_text(json.dumps(actual,indent=2))
    print(f"verified {len(expected)} files, {final.name} {digest}")
