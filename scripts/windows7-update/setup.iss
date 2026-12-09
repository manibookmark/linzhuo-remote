[Setup]
#if Arch == "x64"
AppId={{EC68A5A7-049B-4214-B567-B5F00AD4DFEE}
ArchitecturesAllowed=x64os
ArchitecturesInstallIn64BitMode=x64os
#else
AppId={{EABC94AE-450F-4051-B652-D2ED743E5063}
ArchitecturesAllowed=x86compatible
#endif
AppName=邻桌 Windows 7 兼容版
AppVersion={#PreviewVersion} 兼容预览版
VersionInfoVersion={#PreviewVersion}.0
AppPublisher=Linzhuo Project
MinVersion=6.1sp1
PrivilegesRequired=lowest
DefaultDirName={localappdata}\Programs\Linzhuo-Windows7-{#Arch}
DefaultGroupName=邻桌 Windows 7 兼容版 {#Arch}
DisableProgramGroupPage=yes
AllowNoIcons=yes
SetupIconFile={#PackageDir}\linzhuo.ico
UninstallDisplayIcon={app}\linzhuo.ico
OutputBaseFilename=Linzhuo-{#PreviewVersion}-win7-SP1-{#Arch}-setup
Compression=lzma2/fast
SolidCompression=yes
RestartApplications=no
WizardStyle=modern

[Languages]
Name: "zhcn"; MessagesFile: "{#ChineseMessages}"

[Files]
Source: "{#PackageDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{group}\邻桌 Windows 7 兼容版"; Filename: "{app}\Linzhuo.exe"; WorkingDir: "{app}"; IconFilename: "{app}\linzhuo.ico"

[Run]
Filename: "{app}\Linzhuo.exe"; Description: "打开邻桌 Windows 7 兼容版"; Flags: nowait postinstall skipifsilent; Check: not IsWin7Update
Filename: "{app}\Linzhuo.exe"; WorkingDir: "{app}"; Flags: nowait runasoriginaluser; Check: IsWin7Update

[Code]
function IsWin7Update: Boolean;
var
  Index: Integer;
begin
  Result := False;
  for Index := 1 to ParamCount do
    if CompareText(ParamStr(Index), '/WIN7UPDATE') = 0 then begin
      Result := True;
      Exit;
    end;
end;
