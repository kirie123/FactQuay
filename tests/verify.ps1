# Run from the project root. Docker chooses a private loopback port.
param([switch]$Browser,[switch]$Stress,[switch]$Race)
$ErrorActionPreference = 'Stop'
$prior = @{}
foreach($name in @('FQ_TEST_DATABASE','FQ_BROWSER_TEST','FQ_CHECK_ROUTES','FQ_STRESS','FQ_LOAD','FQ_SOAK','POSTGRES_PASSWORD')) {
    $prior[$name] = [Environment]::GetEnvironmentVariable($name)
    [Environment]::SetEnvironmentVariable($name,$null)
}
function Invoke-FactQuayGo {
    & go @args
    if ($LASTEXITCODE -ne 0) { throw "go failed ($LASTEXITCODE)" }
}
$container = $null
try {
    $env:POSTGRES_PASSWORD = [guid]::NewGuid().ToString('N')
    $id = docker run --rm -d -e POSTGRES_PASSWORD -p 127.0.0.1::5432 postgres:17
    if ($LASTEXITCODE -ne 0 -or $id -notmatch '^[0-9a-f]{64}$') { throw 'Failed to create temporary PostgreSQL' }
    $container = $id
    $endpoint = docker port $container 5432/tcp
    if ($endpoint -notmatch '^127\.0\.0\.1:[0-9]+$') { throw 'Unexpected database endpoint' }
    for ($attempt = 1; $attempt -le 45; $attempt++) {
        docker exec $container pg_isready -q -U postgres -h 127.0.0.1
        if ($LASTEXITCODE -eq 0) { break }
        Start-Sleep -Seconds 1
    }
    if ($LASTEXITCODE -ne 0) { throw 'Database startup timed out' }
    $env:FQ_TEST_DATABASE = "postgres://postgres:$($env:POSTGRES_PASSWORD)@$endpoint/postgres?sslmode=disable"
    if ($Browser) { $env:FQ_BROWSER_TEST = '1' }
    $env:FQ_CHECK_ROUTES = '1'
    Invoke-FactQuayGo mod verify
    Invoke-FactQuayGo vet ./...
    New-Item -ItemType Directory -Path .local -Force | Out-Null
    Invoke-FactQuayGo test -count=1 '-coverpkg=github.com/kirie123/FactQuay/...' '-coverprofile=.local/coverage.out' ./...
    Invoke-FactQuayGo tool cover '-func=.local/coverage.out' | Select-Object -Last 1
    if ($Stress) {
        $env:FQ_STRESS = '1'
        Invoke-FactQuayGo test -count=1 -run TestContention -v ./internal/server
    }
    if ($Race) {
        $env:FQ_TEST_DATABASE = "postgres://postgres:$($env:POSTGRES_PASSWORD)@127.0.0.1:5432/postgres?sslmode=disable"
        docker run --rm --network "container:$container" -e FQ_TEST_DATABASE -v "$((Get-Location).Path):/src:ro" -w /src golang:1.25-bookworm go test -race -count=3 -cover ./...
        if ($LASTEXITCODE -ne 0) { throw 'Race test failed' }
    }
} finally {
    if ($container) { docker stop $container | Out-Null }
    foreach ($name in $prior.Keys) { [Environment]::SetEnvironmentVariable($name,$prior[$name]) }
}
