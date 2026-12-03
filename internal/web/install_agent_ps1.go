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
	source := strings.TrimSpace(s.cfg.NodeSourceURL)
	if source == "" {
		source = defaultSourceURL
	}

	body := strings.ReplaceAll(agentInstallPS1, "__VERSION__", s.version)
	body = strings.ReplaceAll(body, "__SOURCE__", source)

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	_, _ = w.Write([]byte(body))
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

$startup = [Environment]::GetFolderPath("Startup")
$lnk = Join-Path $startup "LDFRP Agent.lnk"

$shell = New-Object -ComObject WScript.Shell
$shortcut = $shell.CreateShortcut($lnk)
$shortcut.TargetPath = $exe
$shortcut.Arguments = "--mode agent --panel-url " + $Panel + " --data " + [char]34 + $dataDir + [char]34
$shortcut.WindowStyle = 7          # 最小化，别弹黑框
$shortcut.Description = "LDFRP 客户端"
$shortcut.Save()

Say "已加入开机启动"

# ---- 立即启动一次 ----

Start-Process -FilePath $exe -ArgumentList @("--mode", "agent", "--panel-url", $Panel, "--data", $dataDir) -WindowStyle Hidden

Write-Host ""
Say "完成。回到面板的「设备」页应该能看到这台机器在线。"
Write-Host ""
Write-Host "  数据目录  $dataDir"
Write-Host "  卸载      删除启动项 $lnk 和 $exe"
Write-Host ""
`
