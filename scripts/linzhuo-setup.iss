#define AppName "邻桌 Linzhuo"
#ifndef AppArch
  #define AppArch "x64"
#endif

[Setup]
AppId={{D829ABAA-9505-4431-ADBD-4009C03DC4BF}
AppName={#AppName}
AppVersion={#AppVersion}
AppPublisher=Linzhuo Project
AppPublisherURL=https://lz.zj-ai.cn/
AppSupportURL=https://github.com/manibookmark/linzhuo-remote/issues
AppUpdatesURL=https://lz.zj-ai.cn/
DefaultDirName={autopf}\Linzhuo
DefaultGroupName={#AppName}
DisableDirPage=yes
DisableProgramGroupPage=yes
AllowNoIcons=yes
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=commandline
#if AppArch == "x86"
ArchitecturesAllowed=x86compatible
#else
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
#endif
MinVersion=10.0
CloseApplications=yes
CloseApplicationsFilter=*.exe
RestartApplications=yes
OutputDir=..\dist
OutputBaseFilename=Linzhuo-{#AppVersion}-windows-{#AppArch}-setup
SetupIconFile=..\assets\brand\linzhuo.ico
UninstallDisplayIcon={app}\Linzhuo.exe
VersionInfoDescription={#AppName} 安装程序
VersionInfoProductName=Linzhuo
VersionInfoVersion={#AppVersion}.0
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
DisableWelcomePage=no

[Languages]
Name: "zhcn"; MessagesFile: "{#ChineseMessages}"

[CustomMessages]
zhcn.LaunchLinzhuo=打开邻桌 Linzhuo
zhcn.AutoStartLinzhuo=开机自动启动邻桌（后台驻留系统托盘）

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"
Name: "autostart"; Description: "{cm:AutoStartLinzhuo}"

[Files]
Source: "{#PackageDir}\Linzhuo.exe"; DestDir: "{app}"; Flags: replacesameversion
Source: "..\LICENSE"; DestDir: "{app}\licenses"; DestName: "MIT.txt"; Flags: ignoreversion
Source: "..\assets\brand\OFL-Yongle.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion
Source: "..\THIRD-PARTY-NOTICES.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion

[Icons]
Name: "{group}\{#AppName}"; Filename: "{app}\Linzhuo.exe"; WorkingDir: "{app}"
Name: "{autodesktop}\{#AppName}"; Filename: "{app}\Linzhuo.exe"; WorkingDir: "{app}"; Tasks: desktopicon

[Registry]
Root: HKA; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "Linzhuo"; ValueData: """{app}\Linzhuo.exe"" --minimized"; Flags: uninsdeletevalue; Tasks: autostart

[Run]
Filename: "{app}\Linzhuo.exe"; Description: "{cm:LaunchLinzhuo}"; Flags: postinstall nowait skipifsilent
Filename: "{app}\Linzhuo.exe"; Flags: nowait skipifnotsilent; Check: ShouldRelaunch

[Code]
// Silent updates relaunch the app; /NOLAUNCH lets scripted installs skip it.
function ShouldRelaunch: Boolean;
var
  I: Integer;
begin
  Result := True;
  for I := 1 to ParamCount do
    if CompareText(ParamStr(I), '/NOLAUNCH') = 0 then
      Result := False;
end;
