; Installer of the Hedioum client for Windows (Inno Setup 6).
; iscc /DAppVersion=0.1.0-beta.5 /DSource=PACKAGE_DIR /DOutput=OUT_DIR hedioum.iss
; PACKAGE_DIR holds hedioum-client.exe, wintun.dll, wintun-LICENSE.txt and window\ (the
; Flutter build). The service, its adapter and its firewall rules are made and removed by
; hedioum-client.exe itself, so the installer only places files and calls it.

#ifndef AppVersion
  #define AppVersion "0.0.0-dev"
#endif
#ifndef Source
  #define Source "..\..\out\package"
#endif
#ifndef Output
  #define Output "..\..\out"
#endif
; The file's own version must be numbers only, e.g. 0.1.0.
#ifndef NumericVersion
  #define NumericVersion "0.0.0"
#endif

[Setup]
AppId={{6865DE69-6F75-4D00-8065-64696F756D01}
AppName=Hedioum
AppVersion={#AppVersion}
AppVerName=Hedioum {#AppVersion}
AppPublisher=Hedioum
AppPublisherURL=https://github.com/hedioum/Hedioum-Pool-Tunnel
AppSupportURL=https://github.com/hedioum/Hedioum-Pool-Tunnel/issues
VersionInfoVersion={#NumericVersion}
DefaultDirName={autopf}\Hedioum
DisableDirPage=yes
DefaultGroupName=Hedioum
DisableProgramGroupPage=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
; Windows 10 1809 and Server 2019.
MinVersion=10.0.17763
OutputDir={#Output}
OutputBaseFilename=hedioum-client-{#AppVersion}-windows-x64-setup
SetupIconFile=..\..\apps\mobile\windows\runner\resources\app_icon.ico
UninstallDisplayIcon={app}\Hedioum.exe
UninstallDisplayName=Hedioum
LicenseFile=..\..\LICENSE
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
; The window is closed for an upgrade; the service is stopped by the program itself.
CloseApplications=yes
RestartApplications=no
SetupLogging=yes
; The login entry below is the person's own (HKCU); only its removal is listed.
UsedUserAreasWarning=no

[Languages]
Name: "en"; MessagesFile: "compiler:Default.isl"

[Files]
Source: "{#Source}\hedioum-client.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Source}\wintun.dll"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Source}\wintun-LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\..\LICENSE"; DestDir: "{app}"; DestName: "LICENSE.txt"; Flags: ignoreversion
Source: "{#Source}\window\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{autoprograms}\Hedioum"; Filename: "{app}\Hedioum.exe"
Name: "{autodesktop}\Hedioum"; Filename: "{app}\Hedioum.exe"; Tasks: desktopicon

[Registry]
; "Open at login" (set by the window) is removed with the program, for the person who
; uninstalls it; other accounts keep an entry Windows skips once the program is gone.
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: none; ValueName: "Hedioum"; Flags: dontcreatekey uninsdeletevalue

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"

[Run]
; Registers and starts the service; after an upgrade it also brings a live connection back.
Filename: "{app}\hedioum-client.exe"; Parameters: "install"; StatusMsg: "Starting the Hedioum service..."; Flags: runhidden waituntilterminated
Filename: "{app}\Hedioum.exe"; Description: "{cm:LaunchProgram,Hedioum}"; Flags: nowait postinstall skipifsilent runasoriginaluser

[UninstallRun]
; Disconnects, lifts the kill switch, removes the service, adapter driver and saved servers.
Filename: "{app}\hedioum-client.exe"; Parameters: "uninstall"; RunOnceId: "RemoveService"; Flags: runhidden waituntilterminated

[Code]
var
  OldStopped, Placed: Boolean;

function OldProgram(): String;
begin
  Result := ExpandConstant('{app}\hedioum-client.exe');
end;

// The running service holds the program open; an older one is told to step aside first.
// A live connection is kept under its kill switch and comes back after the upgrade.
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
begin
  Result := '';
  if FileExists(OldProgram()) then
  begin
    // Set first: a stop that fails halfway may still have ended the service, and
    // "install" (run again in DeinitializeSetup) is safe to repeat.
    OldStopped := True;
    if not Exec(OldProgram(), 'stop-for-upgrade', '', SW_HIDE, ewWaitUntilTerminated, Code) or (Code <> 0) then
      Result := 'The running Hedioum service could not be stopped (code ' + IntToStr(Code) + '). Close Hedioum and try again.';
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
    Placed := True;
end;

// Setup stopped the old service but did not finish: start the old one again.
procedure DeinitializeSetup();
var
  Code: Integer;
begin
  if OldStopped and not Placed and FileExists(OldProgram()) then
    Exec(OldProgram(), 'install', '', SW_HIDE, ewWaitUntilTerminated, Code);
end;
