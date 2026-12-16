# Full-system test of the Windows client on a disposable CI runner (never your own PC: it
# installs the service, reroutes everything, blocks the network and kills things).
# The foreign node runs on the same runner. Built with "-tags e2e", it pins its sockets to
# the physical network card and holds a hard firewall permit above the client's, so its
# traffic neither re-enters the tunnel nor meets the kill switch.
# Usage: windows-e2e.ps1 SETUP_EXE SERVER_EXE [PICTURE_DIR]
param([string]$Setup, [string]$Server, [string]$Shots = "")
$ErrorActionPreference = "Continue"
if (-not $env:CI -or -not $env:GITHUB_RUN_ID) { throw "only for a disposable CI machine" }

$Setup = (Resolve-Path $Setup).Path
if ($Shots) { New-Item -ItemType Directory -Force $Shots | Out-Null; $Shots = (Resolve-Path $Shots).Path }
$Server = (Resolve-Path $Server).Path
$Key = "0123456789abcdef0123456789abcdef"
$Work = Join-Path $env:RUNNER_TEMP "hedioum-e2e"
New-Item -ItemType Directory -Force $Work | Out-Null
$Prog = Join-Path $env:ProgramFiles "Hedioum"
$Client = Join-Path $Prog "hedioum-client.exe"
$Data = Join-Path $env:ProgramData "Hedioum"
$script:Failed = 0

function Pass($n) { Write-Host "PASS  $n" }
function Fail($n, $detail) { Write-Host "FAIL  $n"; if ($detail) { $detail | Select-Object -Last 12 | ForEach-Object { Write-Host "      $_" } }; $script:Failed = 1 }
# check NAME { script block that returns $true or throws }
function Check($n, [scriptblock]$test) {
	# The last thing the block returns decides: $true, or anything that is not empty.
	try { $out = @(& $test 2>&1); $ok = [bool]($out | Select-Object -Last 1) } catch { $out = $_; $ok = $false }
	if ($ok) { Pass $n } else { Fail $n ($out | Out-String).Split("`n") }
}
function Status { try { (& $Client status --json | ConvertFrom-Json).status } catch { $null } }
function Field($f) { $s = Status; if ($s) { $s.$f } }
function WaitState($want, $secs = 60) {
	for ($i = 0; $i -lt $secs; $i++) { if ((Field state) -eq $want) { return $true }; Start-Sleep 1 }
	Write-Output "state: $(Field state) $(Field error)"; $false
}
function Web { curl.exe -fsS -m 15 -o NUL https://www.example.com/; $LASTEXITCODE -eq 0 }
function WebSoon { for ($i = 0; $i -lt 20; $i++) { curl.exe -fsS -m 3 -o NUL https://www.example.com/; if ($LASTEXITCODE -eq 0) { return $true }; Start-Sleep 1 }; $false }
function Locked { (Field locked) -eq $true }
function Engine { Get-CimInstance Win32_Process -Filter "Name='hedioum-client.exe'" | Where-Object { $_.CommandLine -match ' engine$' } }
function ServicePid { (Get-CimInstance Win32_Service -Filter "Name='HedioumClient'").ProcessId }
function OurFilters { (netsh wfp show filters file=- 2>$null | Select-String -SimpleMatch "Hedioum:").Count }

# The physical card, before anything changes.
$route = Get-NetRoute -DestinationPrefix 0.0.0.0/0 | Sort-Object { $_.RouteMetric + (Get-NetIPInterface -InterfaceIndex $_.InterfaceIndex -AddressFamily IPv4).InterfaceMetric } | Select-Object -First 1
$Phys = $route.InterfaceAlias
$PhysIP = (Get-NetIPAddress -InterfaceIndex $route.InterfaceIndex -AddressFamily IPv4 | Select-Object -First 1).IPAddress
$Gateway = $route.NextHop
$LanDNS = (Get-DnsClientServerAddress -InterfaceIndex $route.InterfaceIndex -AddressFamily IPv4).ServerAddresses | Select-Object -First 1
Write-Host "network: $Phys $PhysIP via $Gateway, resolver $LanDNS; $((Get-CimInstance Win32_OperatingSystem).Caption) $([Environment]::OSVersion.Version)"

function Snapshot {
	Get-NetRoute -AddressFamily IPv4 | Where-Object { $_.DestinationPrefix -notmatch '^(224|255)' } | ForEach-Object { "$($_.DestinationPrefix) $($_.InterfaceAlias) $($_.NextHop)" } | Sort-Object
	Get-NetAdapter -IncludeHidden | ForEach-Object { "adapter $($_.Name) $($_.InterfaceDescription)" } | Sort-Object
	Get-DnsClientServerAddress -AddressFamily IPv4 | ForEach-Object { "dns $($_.InterfaceAlias) $($_.ServerAddresses -join ',')" } | Sort-Object
	"filters $(OurFilters)"
	"service $([bool](Get-Service HedioumClient -ErrorAction SilentlyContinue))"
	"data $(Test-Path $Data)"
	"program $(Test-Path $Prog)"
	"entry $(Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\{6865DE69-6F75-4D00-8065-64696F756D01}_is1')"
	"shortcut $(Test-Path (Join-Path $env:ProgramData 'Microsoft\Windows\Start Menu\Programs\Hedioum.lnk'))"
	"profiles $((Get-ChildItem 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\NetworkList\Profiles' | Where-Object { (Get-ItemProperty $_.PSPath).ProfileName -like 'Hedioum*' }).Count)"
	"drivers $((pnputil /enum-drivers | Select-String -SimpleMatch 'wintun.inf').Count)"
}

# DNS packets on the physical card that are neither the server's own (to 1.1.1.1 and
# 8.8.8.8) nor the tunnel's: a leak. pktmon sees every card; only the physical one's
# address counts.
$pcapScript = Join-Path $Work "dns.py"
@'
import struct, sys
data = open(sys.argv[1], "rb").read(); me = sys.argv[2]; ok = {"1.1.1.1", "8.8.8.8"}; found = []
pos, links = 0, []
while pos + 12 <= len(data):
    btype, blen = struct.unpack_from("<II", data, pos)
    if blen < 12: break
    body = data[pos + 8:pos + blen - 4]
    if btype == 1: links.append(struct.unpack_from("<H", body, 0)[0])
    elif btype == 6:
        iface, _, _, cap, _ = struct.unpack_from("<IIIII", body, 0); pkt = body[20:20 + cap]
        if iface < len(links) and links[iface] == 1 and len(pkt) > 14:
            et, off = struct.unpack_from(">H", pkt, 12)[0], 14
            if et == 0x8100: et, off = struct.unpack_from(">H", pkt, 16)[0], 18
            pkt = pkt[off:] if et == 0x0800 else b""
        if len(pkt) >= 24 and pkt[0] >> 4 == 4:
            ihl = (pkt[0] & 15) * 4; proto = pkt[9]
            src, dst = ".".join(map(str, pkt[12:16])), ".".join(map(str, pkt[16:20]))
            if proto in (6, 17) and len(pkt) >= ihl + 4:
                sp, dp = struct.unpack_from(">HH", pkt, ihl)
                if 53 in (sp, dp) and me in (src, dst) and not ok & {src, dst}:
                    found.append(f"{'udp' if proto == 17 else 'tcp'} {src}:{sp} > {dst}:{dp}")
    pos += blen
print("\n".join(sorted(set(found))))
'@ | Set-Content -Encoding ascii $pcapScript
function Capture([scriptblock]$during) {
	$etl = Join-Path $Work "cap.etl"; $pcap = Join-Path $Work "cap.pcapng"
	Remove-Item $etl, $pcap -ErrorAction SilentlyContinue
	pktmon filter remove | Out-Null; pktmon filter add dns -p 53 | Out-Null
	pktmon start --capture --comp nics --pkt-size 0 --file-name $etl | Out-Null
	Start-Sleep 1; & $during | Out-Null; Start-Sleep 2
	pktmon stop | Out-Null; pktmon etl2pcap $etl --out $pcap | Out-Null
	python $pcapScript $pcap $PhysIP
}
function TryOut { # everything a program might do around the tunnel
	foreach ($i in 1..2) {
		$tag = "leak$(Get-Random)"
		Resolve-DnsName "$tag.example.org" -DnsOnly -QuickTimeout -ErrorAction SilentlyContinue | Out-Null
		Resolve-DnsName "$tag-lan.example.org" -Server $LanDNS -DnsOnly -QuickTimeout -ErrorAction SilentlyContinue | Out-Null
		Resolve-DnsName "$tag-tcp.example.org" -Server $LanDNS -TcpOnly -DnsOnly -QuickTimeout -ErrorAction SilentlyContinue | Out-Null
		Resolve-DnsName "$tag-pub.example.org" -Server 9.9.9.9 -DnsOnly -QuickTimeout -ErrorAction SilentlyContinue | Out-Null
		curl.exe -s -m 2 -o NUL https://9.9.9.9/ | Out-Null
	}
}
function Around { curl.exe -fsS -m 4 -o NUL --interface $PhysIP https://1.1.1.1/; $LASTEXITCODE -eq 0 }
function NothingOut { -not (Around) -and -not (Web) }

# The test server.
# The server keeps its certificates in \etc\hedioum of its drive, and once that exists it
# reads its configuration there too; so it lives there from the start.
$serverDir = Join-Path $Work "server"; New-Item -ItemType Directory -Force $serverDir | Out-Null
$etc = Join-Path ([IO.Path]::GetPathRoot($serverDir)) "etc\hedioum"; $etcWasThere = Test-Path $etc
New-Item -ItemType Directory -Force $etc | Out-Null
"{`"role`":`"foreign`",`"auth_token`":`"$Key`",`"egress_ip_mode`":`"ipv4`",`"http_decoy_port`":-1,`"decoy_style`":`"apache`",`"mimics`":[{`"type`":`"tls`",`"port`":18443},{`"type`":`"imaps`",`"port`":18993}]}" | Set-Content -Encoding ascii (Join-Path $etc "hedioum.json")
$env:HEDIOUM_E2E_IFACE = $Phys; $env:HEDIOUM_E2E_DNS = "1.1.1.1"
function ServerUp { $script:ServerProc = Start-Process $Server -ArgumentList "--foreground" -WorkingDirectory $serverDir -RedirectStandardOutput (Join-Path $Work "server.log") -RedirectStandardError (Join-Path $Work "server.err") -PassThru -WindowStyle Hidden; Start-Sleep 3 }
function ServerDown { Get-Process hedioum-tunnel -ErrorAction SilentlyContinue | Stop-Process -Force; Start-Sleep 1 }
ServerUp
if ($ServerProc.HasExited) { Get-Content (Join-Path $Work "server.log"), (Join-Path $Work "server.err"); throw "the test server did not start" }
$Token = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes("{`"v`":2,`"ip`":`"127.0.0.1`",`"auth`":`"$Key`",`"eps`":{`"tls`":18443,`"imaps`":18993,`"smtps`":18465}}")).TrimEnd('=').Replace('+', '-').Replace('/', '_')

# If anything wedges the network, undo it so the runner can still report.
$guard = Start-Process pwsh -WindowStyle Hidden -PassThru -ArgumentList "-NoProfile", "-Command", "Start-Sleep $(if ($env:E2E_LIMIT) { $env:E2E_LIMIT } else { 1500 }); & '$Client' uninstall; Get-Process hedioum-tunnel -ErrorAction SilentlyContinue | Stop-Process -Force"
function KeepLogs { if ($Shots) { Copy-Item (Join-Path $Data "logs\*"), (Join-Path $Work "*.log"), (Join-Path $Work "*.err"), (Join-Path $Work "diag.txt") $Shots -ErrorAction SilentlyContinue } }
function GiveUp($why) {
	KeepLogs
	Get-Content (Join-Path $Data "logs\client.log") -Tail 40 -ErrorAction SilentlyContinue
	Get-Content (Join-Path $Work "server.log"), (Join-Path $Work "server.err") -Tail 20 -ErrorAction SilentlyContinue
	route print -4; netsh wfp show filters file=- | Select-String -Context 0, 3 "Hedioum:" | Select-Object -First 40
	& $Client uninstall; Fail "stopped: $why"; exit 1
}

$before = Snapshot
Check "before: web works" { Web }
$seen = Capture { Resolve-DnsName "probe$(Get-Random).example.org" -Server $LanDNS -DnsOnly -QuickTimeout -ErrorAction SilentlyContinue }
Check "(the leak detector sees a query to the network's resolver)" { $seen -match "> ${LanDNS}:53" }

Write-Host "== install =="
# The installer, silent, as an administrator would roll it out.
function RunSetup { (Start-Process $Setup -ArgumentList "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/LOG=$(Join-Path $Work 'setup.log')" -Wait -PassThru).ExitCode }
Check "the installer runs" { $c = RunSetup; if ($c -ne 0) { Get-Content (Join-Path $Work "setup.log") -Tail 30 }; $c -eq 0 }
Check "the program and the window are in place" { (Test-Path $Client) -and (Test-Path (Join-Path $Prog "Hedioum.exe")) -and (Test-Path (Join-Path $Prog "wintun-LICENSE.txt")) }
Check "it is listed in the Start menu" { Test-Path (Join-Path $env:ProgramData "Microsoft\Windows\Start Menu\Programs\Hedioum.lnk") }
Check "it starts with Windows" { (Get-Service HedioumClient).StartType -eq "Automatic" -and (Get-Service HedioumClient).Status -eq "Running" }
Check "it restarts after a crash" { (sc.exe qfailure HedioumClient) -match "RESTART" }
Check "users cannot change the program" { -not ((Get-Acl $Prog).Access | Where-Object { $_.IdentityReference -match 'Users|Everyone|Authenticated' -and $_.FileSystemRights -match 'Write|Modify|FullControl' -and $_.AccessControlType -eq 'Allow' }) }
Check "users cannot read the state" { $a = (Get-Acl $Data).Access; -not ($a | Where-Object { $_.IdentityReference -notmatch 'SYSTEM|Administrators' }) -and (Get-Acl $Data).AreAccessRulesProtected }

Write-Host "== users =="
$open = "C:\hedioum-e2e"; New-Item -ItemType Directory -Force $open | Out-Null; icacls $open /grant "Users:(OI)(CI)M" | Out-Null
function AsUser($name) {
	$pw = "Hd!" + [guid]::NewGuid().ToString("N").Substring(0, 16)
	net user $name $pw /add /y | Out-Null
	New-Object PSCredential $name, (ConvertTo-SecureString $pw -AsPlainText -Force)
}
$tester = AsUser "tester"; $other = AsUser "other"
function RunAs($cred, $argList) {
	$o = Join-Path $open "$($cred.UserName).txt"
	$p = Start-Process $Client -ArgumentList $argList -Credential $cred -WorkingDirectory $open -RedirectStandardOutput $o -RedirectStandardError "$o.err" -Wait -PassThru
	Get-Content $o, "$o.err" -ErrorAction SilentlyContinue | Out-Host
	$p.ExitCode -eq 0
}
Check "the first user owns the service" { RunAs $tester @("settings", "{}") }
Check "another one gets nothing" { -not (RunAs $other @("settings", "{}")) }
Check "the owner is remembered" { RunAs $tester @("status") }

Write-Host "== connect =="
Check "bad token refused" { "nonsense" | & $Client add; $LASTEXITCODE -ne 0 }
Check "token saved" { $Token | & $Client add --name ci; $LASTEXITCODE -eq 0 }
Check "another user gets no token" { -not (RunAs $other @("share", "--plain", (Field active))) }
$t0 = Get-Date
Check "up" { & $Client up; $LASTEXITCODE -eq 0 }
Check "connected" { WaitState connected 60 }
Write-Host "      took $([int]((Get-Date) - $t0).TotalSeconds)s, exit address $(if (Field exit_ip) { 'known' } else { 'MISSING' })"
if (-not (Web) -or -not (Locked)) { GiveUp "the tunnel carries nothing under the lock" }
Check "web works" { Web }
Check "public addresses route into the tunnel" { (Find-NetRoute -RemoteIPAddress 1.1.1.1 | Select-Object -Last 1).InterfaceAlias -eq "Hedioum" -and (Find-NetRoute -RemoteIPAddress 200.1.1.1 | Select-Object -Last 1).InterfaceAlias -eq "Hedioum" }
Check "the network's gateway stays direct" { (Find-NetRoute -RemoteIPAddress $Gateway | Select-Object -Last 1).InterfaceAlias -eq $Phys }
Check "names resolve" { Resolve-DnsName example.com -Type A -DnsOnly -ErrorAction Stop | Where-Object { $_.IPAddress } }
Check "the adapter's resolver is the tunnel's" { (Get-DnsClientServerAddress -InterfaceAlias Hedioum -AddressFamily IPv4).ServerAddresses -contains "198.18.0.2" }
Check "a hard-coded public resolver is answered through the tunnel" { Resolve-DnsName example.com -Server 9.9.9.9 -Type A -DnsOnly -ErrorAction Stop | Where-Object { $_.IPAddress } }
Check "the network's own resolver is refused" { -not (Resolve-DnsName example.com -Server $LanDNS -DnsOnly -QuickTimeout -ErrorAction SilentlyContinue) }
Check "no IPv6 answers" { -not (Resolve-DnsName www.cloudflare.com -Type AAAA -DnsOnly -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress -match ':' }) }
Check "IPv6 refused at once" { $t = Get-Date; curl.exe -6 -s -m 5 -o NUL "https://[2606:4700:4700::1111]/"; ($LASTEXITCODE -ne 0) -and ((Get-Date) - $t).TotalSeconds -lt 2 }
$leaks = Capture { TryOut; Web }
Check "no DNS leaves around the tunnel" { if ($leaks) { $leaks; $false } else { $true } }
Check "nothing gets around the tunnel" { -not (Around) }
Check "the traffic is counted" { (Field rx) -gt 3000 -and (Field tx_packets) -gt 10 }
& $Client ping | Out-Null; Start-Sleep 4
Check "both pings are measured" { $p = Field ping; $p.server -gt 0 -and $p.real -gt 0 }

Write-Host "== window =="
Write-Host "      APPDATA: '$env:APPDATA'"
if (-not $env:APPDATA) { $env:APPDATA = [Environment]::GetFolderPath("ApplicationData") }
function Picture($name, $lang) {
	$f = Join-Path $env:APPDATA "Hedioum\language"
	try {
		New-Item -ItemType Directory -Force (Split-Path $f) -ErrorAction Stop | Out-Null
		[IO.File]::WriteAllText($f, $lang)
	} catch { Write-Host "      cannot write ${f}: $_" }
	Write-Host "      before: '$(try { [IO.File]::ReadAllText($f) } catch { $_ })'"
	$w = Start-Process (Join-Path $Prog "Hedioum.exe") -PassThru; Start-Sleep 10
	$alive = -not $w.HasExited
	if ($Shots) {
		Add-Type -AssemblyName System.Windows.Forms, System.Drawing
		$b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
		$bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
		[System.Drawing.Graphics]::FromImage($bmp).CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
		$bmp.Save((Join-Path $Shots "$name.png")); $bmp.Dispose()
	}
	Write-Host "      after: '$(try { [IO.File]::ReadAllText($f) } catch { $_ })', windows: $((Get-Process Hedioum -ErrorAction SilentlyContinue).Count)"
	Stop-Process -Id $w.Id -ErrorAction SilentlyContinue
	Wait-Process -Id $w.Id -Timeout 10 -ErrorAction SilentlyContinue
	$alive
}
Check "the window opens (connected, English)" { Picture "connected-en" "en" }
Check "the window opens (connected, Persian)" { Picture "connected-fa" "fa" }

Write-Host "== failures =="
Get-Process -Id (Engine).ProcessId | Stop-Process -Force
Check "engine killed: nothing leaves meanwhile" { -not (Around) }
Check "engine killed: back" { WebSoon }
Check "engine killed: reconnected" { WaitState connected 60 }
Check "the drop was counted" { (Field reconnects) -ge 1 }

Write-Host "== kill switch =="
Check "lock is on while connected" { Locked }
ServerDown; Start-Sleep 8
Check "server lost: nothing leaves" { NothingOut }
Check "server lost: shown as reconnecting" { WaitState reconnecting 5 }
$leaks = Capture { TryOut }
Check "server lost: no DNS leaves" { if ($leaks) { $leaks; $false } else { $true } }
Get-Process -Id (Engine).ProcessId -ErrorAction SilentlyContinue | Stop-Process -Force; Start-Sleep 2
Check "engine dead too: nothing leaves" { NothingOut }
Stop-Process -Id (ServicePid) -Force; Start-Sleep 1
Check "service dead too: nothing leaves" { NothingOut }
Check "the tunnel's adapter went with the engine" { Start-Sleep 3; -not (Get-NetAdapter -Name Hedioum -ErrorAction SilentlyContinue) -or (Engine) }
Start-Sleep 6
Check "the restarted service still holds the lock" { Locked }
ServerUp
Check "server back: reconnects by itself" { WaitState connected 60 }
Check "server back: web works" { Web }

Write-Host "== upgrade while connected =="
$leaks = Capture { $script:upgraded = RunSetup }
Check "upgraded" { $script:upgraded -eq 0 }
Check "no DNS left meanwhile" { if ($leaks) { $leaks; $false } else { $true } }
Check "connected after the upgrade" { WaitState connected 60 }
Check "still locked" { Locked }
Check "web works" { Web }

Write-Host "== down =="
Check "down" { & $Client down; $LASTEXITCODE -eq 0 }
Check "down opens the network" { Around }
Check "down leaves no filters" { (OurFilters) -eq 0 }
Check "down removes the adapter" { -not (Get-NetAdapter -Name Hedioum -ErrorAction SilentlyContinue) }

Write-Host "== kill switch off =="
Check "switch" { & $Client settings '{"kill_switch":false}'; $LASTEXITCODE -eq 0 }
& $Client up | Out-Null
Check "connected" { WaitState connected 60 }
Check "no lock" { -not (Locked) }
Check "DNS is still kept in the tunnel" { -not (Resolve-DnsName example.com -Server $LanDNS -DnsOnly -QuickTimeout -ErrorAction SilentlyContinue) }
ServerDown
Check "server lost: direct internet comes back" { for ($i = 0; $i -lt 30; $i++) { if ((Web) -and (Find-NetRoute -RemoteIPAddress 1.1.1.1 | Select-Object -Last 1).InterfaceAlias -eq $Phys) { return $true }; Start-Sleep 1 }; $false }
ServerUp
Check "server back: tunnel returns" { WaitState connected 60 }
Stop-Process -Id (ServicePid) -Force; Start-Sleep 10
Check "service killed: network restored" { (Find-NetRoute -RemoteIPAddress 1.1.1.1 | Select-Object -Last 1).InterfaceAlias -eq $Phys -and (OurFilters) -eq 0 }
Check "service killed: web works" { Web }
Check "service killed: Windows restarted it" { WaitState disconnected 15 }

Write-Host "== proxy mode =="
Check "switch" { & $Client settings '{"mode":"proxy","kill_switch":true}'; $LASTEXITCODE -eq 0 }
& $Client up | Out-Null
Check "connected" { WaitState connected 60 }
Check "routes untouched" { (Find-NetRoute -RemoteIPAddress 1.1.1.1 | Select-Object -Last 1).InterfaceAlias -eq $Phys }
Check "web through the proxy" { curl.exe -fsS -m 15 -o NUL --socks5-hostname 127.0.0.1:10808 https://www.example.com/; $LASTEXITCODE -eq 0 }
& $Client diag > (Join-Path $Work "diag.txt")
Check "support report has no secrets" { $d = Get-Content -Raw (Join-Path $Work "diag.txt"); $d.Length -gt 100 -and -not $d.Contains($Key) -and -not $d.Contains($Token) }
Check "down" { & $Client down; $LASTEXITCODE -eq 0 }
& $Client settings '{"mode":"system"}' | Out-Null

Write-Host "== without the service =="
$Token | Set-Content -NoNewline (Join-Path $Work "token.txt")
$run = Start-Process $Client -ArgumentList "run" -RedirectStandardInput (Join-Path $Work "token.txt") -RedirectStandardOutput (Join-Path $Work "run.log") -RedirectStandardError (Join-Path $Work "run.err") -PassThru -WindowStyle Hidden
Check "terminal mode connects" { for ($i = 0; $i -lt 40; $i++) { if (Select-String -Quiet " connected" (Join-Path $Work "run.log")) { return $true }; Start-Sleep 1 }; Get-Content (Join-Path $Work "run.log"), (Join-Path $Work "run.err"); $false }
Check "terminal mode carries the web" { Web }
Stop-Process -Id $run.Id -Force; Start-Sleep 1
Check "repair after a kill" { & $Client repair; $LASTEXITCODE -eq 0 }
Check "web works" { Web }

Write-Host "== removal =="
KeepLogs
# The uninstaller hands over to a copy of itself and returns at once; wait for that copy.
Check "the uninstaller runs" { (Start-Process (Join-Path $Prog "unins000.exe") -ArgumentList "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART" -Wait -PassThru).ExitCode -eq 0 }
Check "the uninstaller finishes" { for ($i = 0; $i -lt 120; $i++) { if (-not (Test-Path $Prog) -and -not (Get-Service HedioumClient -ErrorAction SilentlyContinue)) { return $true }; Start-Sleep 1 }; Get-ChildItem -Recurse $Prog -ErrorAction SilentlyContinue; $false }
$after = Snapshot
Check "everything is as before" { $d = Compare-Object $before $after; if ($d) { $d | ForEach-Object { "$($_.SideIndicator) $($_.InputObject)" }; $false } else { $true } }
Check "web works" { Web }

Stop-Process -Id $guard.Id -ErrorAction SilentlyContinue
ServerDown
if (-not $etcWasThere) { Remove-Item -Recurse -Force $etc -ErrorAction SilentlyContinue }
net user tester /delete | Out-Null; net user other /delete | Out-Null
exit $script:Failed
