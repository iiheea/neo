use std::{env, fs, path::PathBuf, process::Command};
fn main() {
    println!("cargo:rerun-if-changed=assets/Rain.ico");
    println!("cargo:rerun-if-changed=Cargo.toml");
    println!("cargo:rerun-if-env-changed=RAIN_RC");
    let ver = env!("CARGO_PKG_VERSION");
    let numbers = ver.replace('.', ",");
    let out = PathBuf::from(env::var_os("OUT_DIR").unwrap());
    let rc = out.join("rain.rc");
    let res = out.join("rain.res");
    fs::write(
        &rc,
        format!(
            r#"
1 ICON "assets/Rain.ico"
1 VERSIONINFO
FILEVERSION {numbers},0
PRODUCTVERSION {numbers},0
FILEOS 0x40004
FILETYPE 1
BEGIN
 BLOCK "StringFileInfo"
 BEGIN
  BLOCK "040904b0"
  BEGIN
   VALUE "ProductName", "Rain\0"
   VALUE "ProductVersion", "{ver}\0"
   VALUE "FileDescription", "Rain\0"
   VALUE "FileVersion", "{ver}.0\0"
   VALUE "InternalName", "Rain\0"
   VALUE "OriginalFilename", "Rain.exe\0"
  END
 END
 BLOCK "VarFileInfo"
 BEGIN
    VALUE "Translation", 0x409, 1200
 END
END"#
        ),
    )
    .unwrap();
    let sdk = PathBuf::from(env::var_os("ProgramFiles(x86)").unwrap_or_default())
        .join("Windows Kits/10/bin");
    let tool = env::var_os("RAIN_RC")
        .map(PathBuf::from)
        .or_else(|| {
            fs::read_dir(sdk)
                .ok()?
                .flatten()
                .map(|d| d.path().join("x64/rc.exe"))
                .filter(|p| p.is_file())
                .max()
        })
        .unwrap_or_else(|| "rc.exe".into());
    assert!(
        Command::new(tool)
            .args(["/nologo", "/fo"])
            .arg(&res)
            .arg(&rc)
            .status()
            .expect("Windows SDK rc.exe")
            .success()
    );
    println!("cargo:rustc-link-arg={}", res.display());
}
