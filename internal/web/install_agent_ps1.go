package web

import (
	"net/http"
	"strings"
)

// Windows 客户端安装脚本。
//
// 用 PowerShell 而不是 .bat：Windows 10/11 自带 PowerShell，
// 而且处理下载、解压、计划任务这些事情比批处理可靠得多。
//
// 这里不注册计划任务，而是用「启动文件夹 + 一个后台启动器」：
// 计划任务需要管理员权限，普通用户装不了；启动文件夹是用户级的，
// 登录后自动运行，不需要任何提权。

// installAgentPS1 输出 PowerShell 安装脚本。
func (s *Server) installAgentPS1(w http.ResponseWriter, r *http.Request) {
	writeScript(w, s.agentPS1Body())
}

// agentPS1Body 渲染 Windows 客户端脚本，卸载入口也用它。
func (s *Server) agentPS1Body() string {
	source := strings.TrimSpace(s.cfg.NodeSourceURL)
	if source == "" {
		source = defaultSourceURL
	}

	body := strings.ReplaceAll(agentInstallPS1, "__VERSION__", s.version)
	body = strings.ReplaceAll(body, "__SOURCE__", source)

	return body
}

const agentInstallPS1 = `# LDFRP 客户端安装脚本（Windows）
#
# 用法（PowerShell）：
#   irm https://<控制台>/install-agent.ps1 | iex
#
# 不需要管理员权限，装到 %LOCALAPPDATA%\ldfrp，登录后自动运行。

$ErrorActionPreference = "Stop"

$Version = "__VERSION__"
$Source  = "__SOURCE__"

# 参数优先从环境变量取。
#
# 面板给的是一条完整命令，用 irm 管道到 iex 执行——这条路径没法传脚本参数
# （iex 执行的是字符串，没有参数位），所以用环境变量在管道前设好。
# 没设才交互式问，方便单独运行脚本。
# 卸载：设 $env:LDFRP_UNINSTALL=1 后执行，或者用单独的卸载脚本。
# 和 Linux 一样不要求面板地址——清理不该依赖网络。
if ($env:LDFRP_UNINSTALL -eq "1") {
    $installDir = Join-Path $env:LOCALAPPDATA "ldfrp"
    $dataDir = Join-Path $env:USERPROFILE ".ldfrp"

    Write-Host "==> 正在卸载设备客户端" -ForegroundColor Green

    Get-Process -Name "ldfrpd" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue

    $startup = [Environment]::GetFolderPath("Startup")
    $lnk = Join-Path $startup "LDFRP Agent.lnk"
    if (Test-Path $lnk) {
        Remove-Item $lnk -Force -ErrorAction SilentlyContinue
        Write-Host "    已删除开机自启项"
    }

    if (Test-Path $installDir) {
        Remove-Item $installDir -Recurse -Force -ErrorAction SilentlyContinue
        Write-Host "    已删除 $installDir"
    }

    if (Test-Path $dataDir) {
        Remove-Item $dataDir -Recurse -Force -ErrorAction SilentlyContinue
        Write-Host "    已删除 $dataDir"
    }

    # 卸载入口与注册项也要一并清掉，否则「设置 → 应用」里会留下一条空条目
    Remove-Item "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\LDFRP-Agent" -Recurse -Force -ErrorAction SilentlyContinue

    $uninstallDir = Join-Path $env:LOCALAPPDATA "ldfrp-uninstall"
    if (Test-Path $uninstallDir) {
        Remove-Item $uninstallDir -Recurse -Force -ErrorAction SilentlyContinue
        Write-Host "    已删除 $uninstallDir"
    }

    Write-Host ""
    Write-Host "==> 设备客户端已卸载。" -ForegroundColor Green
    Write-Host ""
    Write-Host "    面板上这台设备还会显示为离线，可以到「设备」页把它删掉。"
    Write-Host ""
    exit 0
}

$Panel = $env:LDFRP_PANEL
$Token = $env:LDFRP_TOKEN

if (-not $Panel) { $Panel = Read-Host "控制台地址（例如 http://1.2.3.4:8443）" }
if (-not $Token) { $Token = Read-Host "设备令牌" }

if (-not $Panel) { Write-Error "必须填写控制台地址"; exit 1 }
if (-not $Token) { Write-Error "必须填写设备令牌"; exit 1 }

$Panel = $Panel.TrimEnd("/")

function Say($msg)  { Write-Host "==> $msg" -ForegroundColor Green }
function Fail($msg) { Write-Host "错误: $msg" -ForegroundColor Red; exit 1 }

# ---- 下载 ----

# 默认从面板拿：面板第一次收到请求时回源下载并缓存，
# 之后每台机器都从面板取，不用各自去撞外网。
if ($Panel) {
    $Source = "$Panel/dl/{os}/{arch}"
}

$arch = if ([Environment]::Is64BitOperatingSystem) { "amd64" } else { "386" }
$url = $Source.Replace("{os}", "windows").Replace("{arch}", $arch).Replace("{version}", $Version)

Say "下载 $url"

$installDir = Join-Path $env:LOCALAPPDATA "ldfrp"
New-Item -ItemType Directory -Force -Path $installDir | Out-Null

$exe = Join-Path $installDir "ldfrpd.exe"
$tmp = Join-Path $env:TEMP "ldfrpd-download.exe"

try {
    Invoke-WebRequest -Uri $url -OutFile $tmp -UseBasicParsing
} catch {
    Fail "下载失败：$_"
}

if (-not (Test-Path $tmp) -or (Get-Item $tmp).Length -eq 0) {
    Fail "下载到的文件是空的"
}

Move-Item -Force $tmp $exe
Say "已安装 $exe"

# ---- 绑定 ----

Say "正在绑定…"
$dataDir = Join-Path $env:USERPROFILE ".ldfrp"

& $exe "--mode" "agent" "--panel-url" $Panel "--token" $Token "--data" $dataDir "--once-pair"
if ($LASTEXITCODE -ne 0) {
    Fail "绑定失败，请确认令牌是否过期、控制台地址是否可达"
}

Say "绑定成功"

# ---- 开机启动 ----
#
# 用启动文件夹 + 隐藏窗口的快捷方式：计划任务要管理员权限，
# 普通用户装不了。

# 启动器写成 .vbs：直接放快捷方式的话，Windows 会给控制台程序开一个黑框，
# 快捷方式的 WindowStyle 只能把它最小化，框还在——用户一关，进程就没了，
# 面板上这台设备就变成离线。WScript.Shell.Run 的第二个参数传 0 才是真正的
# 隐藏窗口，全程看不见。
#
# 编码用 UTF-16 LE 带 BOM：wscript 默认按系统 ANSI 代码页读脚本文件，
# 用户名里有中文时路径会变成乱码，程序找不到。
$launcher = Join-Path $installDir "start.vbs"

# VBScript 里双引号是靠自己转义的：整个参数要当成一个字符串，
# 所以开头和结尾都得是三个引号（一个开启字符串、一个转义出来的引号）。
# 这里用单引号字符串拼，避免和 PowerShell 的双引号转义混在一起；
# 换行用 [char] 拼，不写反引号——这段代码本身在 Go 的原始字符串里。
$nl  = [string][char]13 + [string][char]10
$vbs = ('Set sh = CreateObject("WScript.Shell")' + $nl +
        'sh.Run """{0}"" --mode agent --panel-url {1} --data ""{2}""", 0, False' + $nl) -f ($exe, $Panel, $dataDir)

# UTF-16 LE 带 BOM：wscript 默认按系统 ANSI 代码页读脚本文件，
# 用户名里有中文时路径会变成乱码，程序找不到。
[System.IO.File]::WriteAllText($launcher, $vbs, (New-Object System.Text.UnicodeEncoding $false, $true))

$startup = [Environment]::GetFolderPath("Startup")
$lnk = Join-Path $startup "LDFRP Agent.lnk"

# 快捷方式指向 wscript，参数是启动器路径。这样改 start.vbs 就行，
# 不必再去动启动文件夹里的东西。
$shell = New-Object -ComObject WScript.Shell
$shortcut = $shell.CreateShortcut($lnk)
$shortcut.TargetPath = Join-Path $env:SystemRoot "System32\wscript.exe"
$shortcut.Arguments = [char]34 + $launcher + [char]34
$shortcut.WindowStyle = 7
$shortcut.Description = "LDFRP 客户端"
$shortcut.Save()

Say "已加入开机启动"

# ---- 卸载入口 ----
#
# 注册到「设置 → 应用」，让用户按平常的方式卸载。
#
# 卸载脚本放在独立目录：它要删掉安装目录，如果自己就在里面，
# 删到一半会把正在运行的自己干掉。
$uninstallDir = Join-Path $env:LOCALAPPDATA "ldfrp-uninstall"
New-Item -ItemType Directory -Force -Path $uninstallDir | Out-Null

$uninstallCmd = Join-Path $uninstallDir "uninstall.cmd"

$batch = @"
@echo off
chcp 65001 >nul
setlocal
echo 正在卸载 LDFRP 设备客户端...
taskkill /f /im ldfrpd.exe >nul 2>&1
ping -n 3 127.0.0.1 >nul
del /f /q "%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\LDFRP Agent.lnk" >nul 2>&1
rmdir /s /q "%LOCALAPPDATA%\ldfrp" >nul 2>&1
rmdir /s /q "%USERPROFILE%\.ldfrp" >nul 2>&1
reg delete "HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\LDFRP-Agent" /f >nul 2>&1
echo 已完成。
rem 交给独立进程删除本脚本所在目录，否则删不掉自身
start "" /b cmd /c "ping -n 3 127.0.0.1 >nul & rmdir /s /q ""%LOCALAPPDATA%\ldfrp-uninstall"""
"@

# 写入批处理前统一成 CRLF。
#
# 脚本模板里的换行是 LF，cmd 解析 LF 时会把行尾字符算进命令里：
# 中文行报「'xxx' is not recognized」，累及后面的删除步骤。
$crlf  = [string][char]13 + [string][char]10
$batch = ($batch -split "\r?\n") -join $crlf

# 无 BOM 的 UTF-8，配合首行的 chcp 65001。
#
# 不能用 -Encoding Default：Windows PowerShell 5.1 下是 ANSI，
# PowerShell 7 下却是 UTF-8，同一个脚本在两种环境里写出不同编码。
# BOM 也不要——cmd 会把 BOM 当成命令的一部分。
$utf8 = New-Object System.Text.UTF8Encoding $false
[System.IO.File]::WriteAllText($uninstallCmd, $batch, $utf8)

$uninstallKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\LDFRP-Agent"
New-Item -Path $uninstallKey -Force | Out-Null
Set-ItemProperty -Path $uninstallKey -Name "DisplayName"     -Value "LDFRP 设备客户端"
Set-ItemProperty -Path $uninstallKey -Name "DisplayVersion"  -Value $Version
Set-ItemProperty -Path $uninstallKey -Name "Publisher"       -Value "LDFRP"
Set-ItemProperty -Path $uninstallKey -Name "InstallLocation" -Value $installDir
Set-ItemProperty -Path $uninstallKey -Name "DisplayIcon"     -Value $exe
Set-ItemProperty -Path $uninstallKey -Name "UninstallString" -Value ('"' + $uninstallCmd + '"')
Set-ItemProperty -Path $uninstallKey -Name "NoModify"        -Value 1 -Type DWord
Set-ItemProperty -Path $uninstallKey -Name "NoRepair"        -Value 1 -Type DWord

Say "已注册卸载入口"

# ---- 立即启动一次 ----

Start-Process -FilePath $exe -ArgumentList @("--mode", "agent", "--panel-url", $Panel, "--data", $dataDir) -WindowStyle Hidden

Write-Host ""
Say "完成。回到面板的「设备」页应该能看到这台机器在线。"
Write-Host ""
Write-Host "  数据目录  $dataDir"
Write-Host "  卸载      在「设置 → 应用 → 已安装的应用」中找到「LDFRP 设备客户端」"
Write-Host ""
`
