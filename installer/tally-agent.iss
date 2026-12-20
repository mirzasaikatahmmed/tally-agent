; Inno Setup script for the Tally agent. Built by the release workflow:
;   ISCC /DAppVersion=0.1.0 installer\tally-agent.iss     (needs dist\tally-agent-windows-amd64.exe first)
; Silent install: tally-agent-setup.exe /VERYSILENT /ERPURL=https://... /TOKEN=... /BOOKSFROM=2024-03-01
; The three answers are optional: everything can be entered later in the Tally Agent window.

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif

[Setup]
AppId={{6F1B7D52-3C0E-4B7A-9D55-2A8E0C41F7B3}
AppName=Tally Agent
AppVersion={#AppVersion}
VersionInfoVersion={#AppVersion}
DefaultDirName={autopf}\TallyAgent
DisableProgramGroupPage=yes
DisableDirPage=auto
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=..\dist
OutputBaseFilename=tally-agent-setup
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
UninstallDisplayName=Tally Agent
UninstallDisplayIcon={app}\tally-agent.exe
SetupIconFile=..\assets\icon.ico
CloseApplications=no

[Files]
Source: "..\dist\tally-agent-windows-amd64.exe"; DestDir: "{app}"; DestName: "tally-agent.exe"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\Tally Agent"; Filename: "{app}\tally-agent.exe"; Parameters: "gui"; WorkingDir: "{app}"; Flags: runminimized
Name: "{autodesktop}\Tally Agent"; Filename: "{app}\tally-agent.exe"; Parameters: "gui"; WorkingDir: "{app}"; Flags: runminimized

[Run]
Filename: "{app}\tally-agent.exe"; Parameters: "install"; Flags: runhidden waituntilterminated; StatusMsg: "Starting the agent..."
Filename: "{app}\tally-agent.exe"; Parameters: "gui"; Flags: postinstall nowait skipifsilent runminimized; Description: "Open Tally Agent now"

[UninstallRun]
Filename: "{app}\tally-agent.exe"; Parameters: "uninstall"; Flags: runhidden; RunOnceId: "RemoveTask"
Filename: "{sys}\taskkill.exe"; Parameters: "/F /IM tally-agent.exe"; Flags: runhidden; RunOnceId: "StopAgent"

[UninstallDelete]
Type: filesandordirs; Name: "{app}"

[Code]
var
  ConnectionPage: TInputQueryWizardPage;

function ConfigPath: String;
begin
  Result := AddBackslash(WizardDirValue) + 'agent.json';
end;

function ConfigExists: Boolean;
begin
  Result := FileExists(ConfigPath);
end;

function IsDate(const S: String): Boolean;
var
  I: Integer;
begin
  Result := Length(S) = 10;
  if not Result then Exit;
  for I := 1 to 10 do
    if (I = 5) or (I = 8) then
    begin
      if S[I] <> '-' then Result := False;
    end
    else if (S[I] < '0') or (S[I] > '9') then
      Result := False;
end;

function HasBadChars(const S: String): Boolean;
begin
  Result := (Pos('"', S) > 0) or (Pos('\', S) > 0) or (Pos(' ', S) > 0);
end;

{ Returns an empty string when the answers are usable, otherwise what to fix. All three may be left empty. }
function Problem(const Url, Token, BooksFrom: String): String;
begin
  Result := '';
  if (Url <> '') and (Pos('https://', Url) <> 1) and (Pos('http://', Url) <> 1) then
    Result := 'The ERP address must start with https://'
  else if HasBadChars(Token) or HasBadChars(Url) then
    Result := 'Paste the agent secret and the address exactly as the ERP showed them (no spaces).'
  else if (Url <> '') and (Token = '') then
    Result := 'Enter the agent secret too, or leave both empty and fill them in later in the Tally Agent window.'
  else if (Url = '') and (Token <> '') then
    Result := 'Enter the ERP address too, or leave both empty and fill them in later in the Tally Agent window.'
  else if (BooksFrom <> '') and not IsDate(BooksFrom) then
    Result := 'The first day of the books must look like 2024-03-01.';
end;

procedure InitializeWizard;
begin
  ConnectionPage := CreateInputQueryPage(wpSelectDir, 'ERP connection',
    'Where is the ERP, and which branch is this computer for?',
    'Optional: you can also enter these later in the Tally Agent window. In the ERP open Settings > Branches, edit the branch and press "Agent secret" (shown once).');
  ConnectionPage.Add('ERP address (for example https://api.example.com):', False);
  ConnectionPage.Add('Agent secret:', True);
  ConnectionPage.Add('First day of the books (yyyy-mm-dd, optional):', False);
  ConnectionPage.Values[0] := ExpandConstant('{param:ERPURL|}');
  ConnectionPage.Values[1] := ExpandConstant('{param:TOKEN|}');
  ConnectionPage.Values[2] := ExpandConstant('{param:BOOKSFROM|}');
end;

function ShouldSkipPage(PageID: Integer): Boolean;
begin
  Result := (PageID = ConnectionPage.ID) and ConfigExists;
end;

function NextButtonClick(CurPageID: Integer): Boolean;
var
  Message: String;
begin
  Result := True;
  if CurPageID = ConnectionPage.ID then
  begin
    Message := Problem(Trim(ConnectionPage.Values[0]), Trim(ConnectionPage.Values[1]), Trim(ConnectionPage.Values[2]));
    if Message <> '' then
    begin
      MsgBox(Message, mbError, MB_OK);
      Result := False;
    end;
  end;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
  Message: String;
begin
  Result := '';
  if not ConfigExists then
  begin
    Message := Problem(Trim(ConnectionPage.Values[0]), Trim(ConnectionPage.Values[1]), Trim(ConnectionPage.Values[2]));
    if Message <> '' then
    begin
      Result := Message;
      Exit;
    end;
  end;
  { Reinstalling over a running agent: stop it so its file can be replaced. }
  Exec(ExpandConstant('{sys}\schtasks.exe'), '/End /TN TallyAgent', '', SW_HIDE, ewWaitUntilTerminated, Code);
  Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM tally-agent.exe', '', SW_HIDE, ewWaitUntilTerminated, Code);
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Json: String;
  Code: Integer;
begin
  if (CurStep = ssPostInstall) and not ConfigExists then
  begin
    Json := '{' + #13#10 +
      '  "erp_url": "' + Trim(ConnectionPage.Values[0]) + '",' + #13#10 +
      '  "agent_token": "' + Trim(ConnectionPage.Values[1]) + '",' + #13#10 +
      '  "books_from": "' + Trim(ConnectionPage.Values[2]) + '"' + #13#10 + '}' + #13#10;
    SaveStringToFile(ConfigPath, Json, False);
    { The file holds the agent secret: only SYSTEM and Administrators may read it. }
    Exec(ExpandConstant('{sys}\icacls.exe'), '"' + ConfigPath + '" /inheritance:r /grant:r *S-1-5-18:F *S-1-5-32-544:F', '', SW_HIDE, ewWaitUntilTerminated, Code);
  end;
end;
