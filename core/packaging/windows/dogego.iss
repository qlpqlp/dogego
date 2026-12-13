; Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
; SPDX-License-Identifier: MIT
;
; DogeGo Windows installer (Inno Setup 6.3 or newer, free and open source).
; Built by packaging/package.ps1 or the release workflow; values come from /D defines:
;   ISCC /DAppVersion=0.1.1-beta /DAppVersionNumeric=0.1.1 /DSourceExe=..\..\dist\windows\dogego.exe
;        /DArtDir=..\..\dist\work\art /DOutputDir=..\..\dist\windows packaging\windows\dogego.iss

#ifndef AppVersion
  #define AppVersion "0.0.0-dev"
#endif
#ifndef AppVersionNumeric
  #define AppVersionNumeric "0.0.0"
#endif
#ifndef SourceExe
  #error Pass /DSourceExe=path\to\dogego.exe (GUI build, -ldflags -H=windowsgui)
#endif
#ifndef ArtDir
  #error Pass /DArtDir=path (output of: go run ./packaging/tools/pkgtool images -out DIR)
#endif
#ifndef OutputDir
  #define OutputDir "..\..\dist\windows"
#endif
#ifndef SourceRoot
  #define SourceRoot "..\.."
#endif
#ifndef AppArch
  #define AppArch "x64"
#endif
#ifndef ArchitecturesAllowedValue
  #define ArchitecturesAllowedValue "x64compatible"
#endif

; Never change AppIdValue: Windows uses it to find the installed copy for upgrades and uninstall.
#define AppIdValue "7B1D5E5A-3C2F-4D8E-9A61-D06E60D0E001"
#define AppName "DogeGo"
#define AppPublisher "Paulo Vidal"
#define AppURL "https://dogego.org"

[Setup]
AppId={{{#AppIdValue}}
AppName={#AppName}
AppVersion={#AppVersion}
AppVerName={#AppName} {#AppVersion}
AppPublisher={#AppPublisher}
AppPublisherURL={#AppURL}
AppSupportURL=https://github.com/dogego-org/dogego/issues
AppUpdatesURL=https://github.com/dogego-org/dogego/releases
; LegalCopyright in the setup exe is capped at 100 characters, so this line uses ©.
AppCopyright=© 2026 Paulo Vidal | https://github.com/dogecoinfoundation | https://github.com/dogego-org
AppComments=Fast full Dogecoin node with wallet and web dashboard
VersionInfoVersion={#AppVersionNumeric}.0
VersionInfoProductVersion={#AppVersionNumeric}.0
VersionInfoProductTextVersion={#AppVersion}
VersionInfoDescription={#AppName} Setup
VersionInfoCompany={#AppPublisher}
DefaultDirName={autopf}\{#AppName}
DefaultGroupName={#AppName}
DisableProgramGroupPage=yes
DisableWelcomePage=no
LicenseFile={#SourceRoot}\LICENSE
SetupIconFile={#ArtDir}\dogego.ico
UninstallDisplayIcon={app}\dogego.ico
UninstallDisplayName={#AppName} {#AppVersion}
WizardStyle=modern
WizardImageFile={#ArtDir}\wizard-100.bmp,{#ArtDir}\wizard-125.bmp,{#ArtDir}\wizard-150.bmp,{#ArtDir}\wizard-175.bmp,{#ArtDir}\wizard-200.bmp
WizardSmallImageFile={#ArtDir}\wizard-small-100.bmp,{#ArtDir}\wizard-small-125.bmp,{#ArtDir}\wizard-small-150.bmp,{#ArtDir}\wizard-small-175.bmp,{#ArtDir}\wizard-small-200.bmp
WizardImageStretch=no
ArchitecturesAllowed={#ArchitecturesAllowedValue}
ArchitecturesInstallIn64BitMode={#ArchitecturesAllowedValue}
MinVersion=10.0
PrivilegesRequired=admin
; DogeGo flushes chain data on exit; Setup waits for the DogeGoNodeRunning mutex
; instead of letting Restart Manager terminate the node.
CloseApplications=no
RestartApplications=no
OutputDir={#OutputDir}
OutputBaseFilename={#AppName}-{#AppVersion}-Setup-{#AppArch}
Compression=lzma2/max
SolidCompression=yes

; First language is the default. Codes match DogeGo UI locales (en, fr, pt-PT, de, zh, ja).
[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"
Name: "french"; MessagesFile: "compiler:Languages\French.isl"
Name: "portuguese"; MessagesFile: "compiler:Languages\Portuguese.isl"
Name: "german"; MessagesFile: "compiler:Languages\German.isl"
; Chinese Simplified is not in every Inno Setup install; ship it under packaging/windows/languages.
Name: "chinesesimplified"; MessagesFile: "languages\ChineseSimplified.isl"
Name: "japanese"; MessagesFile: "compiler:Languages\Japanese.isl"

[CustomMessages]
english.StartupGroup=Startup:
english.StartupTask=Start DogeGo automatically when I sign in (keeps the node running after a reboot)
english.RegisterAutostart=Registering DogeGo to start at sign-in...
english.NodeStillRunning=DogeGo is still running.%n%nRight-click the DogeGo icon in the notification area and choose "Shutdown Node". Wait until it has saved its chain data and closed, then click Retry.
english.ShortcutComment=Start the DogeGo Dogecoin node and open the dashboard
french.StartupGroup=Démarrage :
french.StartupTask=Démarrer DogeGo automatiquement à la connexion (le nœud continue après un redémarrage)
french.RegisterAutostart=Enregistrement du démarrage automatique de DogeGo...
french.NodeStillRunning=DogeGo est encore en cours d'exécution.%n%nCliquez avec le bouton droit sur l'icône DogeGo dans la zone de notification et choisissez « Arrêter le nœud ». Attendez qu'il ait enregistré la chaîne et se soit fermé, puis cliquez sur Réessayer.
french.ShortcutComment=Démarrer le nœud Dogecoin DogeGo et ouvrir le tableau de bord
portuguese.StartupGroup=Arranque:
portuguese.StartupTask=Iniciar o DogeGo automaticamente ao iniciar sessão (o nó continua após um reinício)
portuguese.RegisterAutostart=A registar o arranque do DogeGo com a sessão...
portuguese.NodeStillRunning=O DogeGo ainda está em execução.%n%nClique com o botão direito no ícone do DogeGo na área de notificação e escolha « Encerrar nó ». Aguarde até gravar os dados da cadeia e fechar, depois clique em Repetir.
portuguese.ShortcutComment=Iniciar o nó Dogecoin DogeGo e abrir o painel
german.StartupGroup=Autostart:
german.StartupTask=DogeGo automatisch bei der Anmeldung starten (Knoten läuft nach einem Neustart weiter)
german.RegisterAutostart=DogeGo-Autostart wird registriert...
german.NodeStillRunning=DogeGo läuft noch.%n%nRechtsklick auf das DogeGo-Symbol im Infobereich und «Knoten herunterfahren» wählen. Warten, bis die Ketten-Daten gespeichert und das Programm beendet sind, dann auf Wiederholen klicken.
german.ShortcutComment=DogeGo-Dogecoin-Knoten starten und Dashboard öffnen
chinesesimplified.StartupGroup=启动:
chinesesimplified.StartupTask=登录时自动启动 DogeGo（重启后节点继续运行）
chinesesimplified.RegisterAutostart=正在注册 DogeGo 登录自启动...
chinesesimplified.NodeStillRunning=DogeGo 仍在运行。%n%n请右键点击通知区中的 DogeGo 图标，选择“关闭节点”。等待它保存链数据并退出后，再点击“重试”。
chinesesimplified.ShortcutComment=启动 DogeGo Dogecoin 节点并打开控制面板
japanese.StartupGroup=スタートアップ:
japanese.StartupTask=サインイン時に DogeGo を自動起動（再起動後もノードを維持）
japanese.RegisterAutostart=DogeGo のサインイン自動起動を登録しています...
japanese.NodeStillRunning=DogeGo はまだ実行中です。%n%n通知領域の DogeGo アイコンを右クリックし、「ノードをシャットダウン」を選んでください。チェーンデータの保存と終了が終わるまで待ってから、再試行をクリックしてください。
japanese.ShortcutComment=DogeGo Dogecoin ノードを起動してダッシュボードを開く

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked
Name: "startup"; Description: "{cm:StartupTask}"; GroupDescription: "{cm:StartupGroup}"; Check: not IsUpgrade

[InstallDelete]
; Leftovers from in-place self-updates and older layouts. User data lives in the
; data directory chosen in the setup wizard and is never touched here.
Type: files; Name: "{app}\dogego.exe.prev"
Type: files; Name: "{app}\dogego.exe.old"
Type: files; Name: "{app}\dogego.exe.bak"
Type: files; Name: "{app}\.dogego-update-probe-*"

[Files]
Source: "{#SourceExe}"; DestDir: "{app}"; DestName: "dogego.exe"; Flags: ignoreversion
Source: "{#ArtDir}\dogego.ico"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceRoot}\LICENSE"; DestDir: "{app}"; DestName: "LICENSE.txt"; Flags: ignoreversion

[Icons]
Name: "{group}\{#AppName}"; Filename: "{app}\dogego.exe"; IconFilename: "{app}\dogego.ico"; Comment: "{cm:ShortcutComment}"
Name: "{group}\Uninstall {#AppName}"; Filename: "{uninstallexe}"; IconFilename: "{app}\dogego.ico"
Name: "{autodesktop}\{#AppName}"; Filename: "{app}\dogego.exe"; IconFilename: "{app}\dogego.ico"; Tasks: desktopicon

[Run]
; runasoriginaluser: sign-in autostart is per user (Task Scheduler / HKCU Run) and must
; be registered for the person who ran Setup, not the elevated administrator token.
Filename: "{app}\dogego.exe"; Parameters: "autostart enable"; Flags: runhidden runasoriginaluser waituntilterminated; Tasks: startup; StatusMsg: "{cm:RegisterAutostart}"
Filename: "{app}\dogego.exe"; Parameters: "autostart disable -if-unconfigured"; Flags: runhidden runasoriginaluser waituntilterminated; Tasks: not startup; Check: not IsUpgrade
Filename: "{app}\dogego.exe"; Description: "{cm:LaunchProgram,{#AppName}}"; Flags: nowait postinstall skipifsilent runasoriginaluser
Filename: "{app}\dogego.exe"; Parameters: "{code:RelaunchParams}"; Flags: nowait runasoriginaluser; Check: IsUpdateMode

[UninstallRun]
Filename: "{app}\dogego.exe"; Parameters: "autostart disable"; Flags: runhidden waituntilterminated; RunOnceId: "DogeGoAutostartOff"

[UninstallDelete]
Type: files; Name: "{app}\dogego.exe.prev"
Type: files; Name: "{app}\dogego.exe.old"
Type: files; Name: "{app}\dogego.exe.bak"
Type: files; Name: "{app}\.dogego-update-probe-*"

[Code]
const
  RunningMutex = 'DogeGoNodeRunning';
  UninstallKey = 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{{#AppIdValue}}_is1';

function IsUpgrade: Boolean;
var
  S: String;
begin
  Result := RegQueryStringValue(HKLM, UninstallKey, 'UninstallString', S) or
            RegQueryStringValue(HKCU, UninstallKey, 'UninstallString', S);
end;

{ /UPDATE=1 is passed by DogeGo's in-app updater, which also passes /CONF= when the node ran with -conf. }
function IsUpdateMode: Boolean;
begin
  Result := ExpandConstant('{param:UPDATE|0}') = '1';
end;

function RelaunchParams(Param: String): String;
var
  Conf: String;
begin
  Result := 'node -nobrowser';
  Conf := ExpandConstant('{param:CONF|}');
  if Conf <> '' then
    Result := Result + ' -conf "' + Conf + '"';
end;

function WaitForNodeExit(Seconds: Integer): Boolean;
var
  I: Integer;
begin
  for I := 1 to Seconds do
  begin
    if not CheckForMutexes(RunningMutex) then
    begin
      Result := True;
      exit;
    end;
    Sleep(1000);
  end;
  Result := not CheckForMutexes(RunningMutex);
end;

{ A running node holds RunningMutex. Silent updates wait for the graceful shutdown
  (chain data flush) the updater already started; interactive runs ask the user. }
function EnsureNodeStopped(Silent: Boolean): Boolean;
begin
  Result := True;
  if not CheckForMutexes(RunningMutex) then
    exit;
  if Silent and WaitForNodeExit(300) then
    exit;
  while CheckForMutexes(RunningMutex) do
  begin
    if SuppressibleMsgBox(CustomMessage('NodeStillRunning'),
        mbError, MB_RETRYCANCEL, IDCANCEL) = IDCANCEL then
    begin
      Result := False;
      exit;
    end;
    WaitForNodeExit(5);
  end;
end;

function InitializeSetup: Boolean;
begin
  Result := EnsureNodeStopped(WizardSilent or IsUpdateMode);
end;

function InitializeUninstall: Boolean;
begin
  Result := EnsureNodeStopped(UninstallSilent);
end;

{ Map Inno language id → DogeGo UI locale (ui/static/locales). }
function InstallerLocaleCode: String;
begin
  case ActiveLanguage of
    'french': Result := 'fr';
    'portuguese': Result := 'pt-PT';
    'german': Result := 'de';
    'chinesesimplified': Result := 'zh';
    'japanese': Result := 'ja';
  else
    Result := 'en';
  end;
end;

{ Seed %AppData%\DogeGo\installer-locale so the dashboard / setup wizard
  can open in the language chosen in this Setup dialog (localStorage wins later). }
procedure CurStepChanged(CurStep: TSetupStep);
var
  Dir, Path: String;
begin
  if (CurStep <> ssPostInstall) or IsUpdateMode then
    exit;
  Dir := ExpandConstant('{userappdata}\DogeGo');
  if not ForceDirectories(Dir) then
    exit;
  Path := Dir + '\installer-locale';
  SaveStringToFile(Path, InstallerLocaleCode + #13#10, False);
end;
