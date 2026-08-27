# 一键压测脚本：确保服务最新 -> 等待就绪 -> 运行 500 并发 WebSocket 压测
# 用法: powershell -ExecutionPolicy Bypass -File benchmark\run-benchmark.ps1
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot

Write-Host "==> [1/3] 构建并启动服务 (docker compose)"
docker compose -f "$root\docker-compose.yml" up -d --build
if ($LASTEXITCODE -ne 0) { throw "docker compose 启动失败" }

Write-Host "==> [2/3] 等待服务就绪 (http://localhost:8080)"
$ready = $false
for ($i = 0; $i -lt 60; $i++) {
    try {
        $r = Invoke-WebRequest -Uri "http://localhost:8080/" -UseBasicParsing -TimeoutSec 3
        if ($r.StatusCode -eq 200) { $ready = $true; break }
    } catch { }
    Start-Sleep -Seconds 2
}
if (-not $ready) { throw "服务未就绪，请检查 docker compose ps / docker compose logs app" }

Write-Host "==> [3/3] 运行 500 并发 WebSocket 压测（约 2 分钟）"
Write-Host "    压测容器与 im-app 共享网络命名空间，直连 localhost:8080，避免宿主机端口/代理干扰"
docker run --rm --network container:im-app -v "${root}\benchmark:/benchmark" -w /benchmark -e GOPROXY=https://goproxy.cn,direct docker.xuanyuan.run/golang:1.25-alpine sh -c "go build -o /tmp/benchmark-linux main.go && /tmp/benchmark-linux"
if ($LASTEXITCODE -ne 0) { throw "压测执行失败" }
Write-Host ""
Write-Host "压测完成，结果已输出如上。"