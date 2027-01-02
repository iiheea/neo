#ifndef RainSource
  #define RainSource SourcePath + "..\package"
#endif
[Setup]
AppId={{D4660AB3-A63E-4615-8359-C12702AC7588}
AppName=Rain
AppVersion=0.3.5
AppVerName=Rain 0.3.5
VersionInfoVersion=0.3.5.0
VersionInfoDescription=Rain Setup
VersionInfoProductName=Rain
DefaultDirName={localappdata}\Programs\Rain
DefaultGroupName=Rain
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
WizardStyle=modern
DisableProgramGroupPage=yes
DisableDirPage=no
UsePreviousAppDir=yes
UninstallDisplayIcon={app}\Rain.exe
OutputBaseFilename=Rain-setup-0.3.5
OutputDir=..\output\Rain-0.3.5
SetupIconFile={#RainSource}\Rain.ico
Compression=lzma2/fast
SolidCompression=yes
CloseApplications=no
AppMutex=Local\Rain-Native-Instance
RestartApplications=no
AllowCancelDuringInstall=no
SetupLogging=yes
[Languages]
Name: "chinesesimp"; MessagesFile: "compiler:Languages\ChineseSimplified.isl"
[Files]
Source: "{#RainSource}\Rain.installed"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#RainSource}\runtime\cn-*.srs"; DestDir: "{app}\runtime"; Flags: ignoreversion
Source: "{#RainSource}\runtime\cn-*.sha256"; DestDir: "{app}\runtime"; Flags: ignoreversion
Source: "{#RainSource}\Rain.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#RainSource}\Rain.ico"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#RainSource}\README.md"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#RainSource}\BUILD.json"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#RainSource}\runtime\xray.exe"; DestDir: "{app}\runtime"; Flags: ignoreversion
Source: "{#RainSource}\runtime\sing-box.exe"; DestDir: "{app}\runtime"; Flags: ignoreversion
Source: "{#RainSource}\runtime\wintun.dll"; DestDir: "{app}\runtime"; Flags: ignoreversion
Source: "{#RainSource}\runtime\libcronet.dll"; DestDir: "{app}\runtime"; Flags: ignoreversion
Source: "{#RainSource}\runtime\geoip.dat"; DestDir: "{app}\runtime"; Flags: ignoreversion
Source: "{#RainSource}\runtime\geosite.dat"; DestDir: "{app}\runtime"; Flags: ignoreversion
Source: "{#RainSource}\licenses\*.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion overwritereadonly
[Icons]
Name: "{autoprograms}\Rain"; Filename: "{app}\Rain.exe"; WorkingDir: "{app}"; IconFilename: "{app}\Rain.ico"
Name: "{autoprograms}\Rain 恢复网络"; Filename: "{app}\Rain.exe"; Parameters: "--restore-network"; WorkingDir: "{app}"; IconFilename: "{app}\Rain.ico"; Comment: "断开 Rain 并还原本次接管的网络设置"
[Run]
Filename: "{app}\Rain.exe"; Description: "Rain"; Flags: postinstall nowait skipifsilent
[Code]
function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := '';
  if FindWindowByClassName('Rain.Native.TrayMenu') <> 0 then
    Result := '请先右键任务栏中的 Rain 图标，选择“退出软件”，再继续安装。';
end;
