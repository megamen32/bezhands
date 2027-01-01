# Runs the Windows tests of the ordinary user the way the client runs: as a
# system task, on a machine where somebody is signed in.
$ErrorActionPreference = 'Stop'
$dir = Join-Path $env:ProgramData ('bezhands-signed-in-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $dir | Out-Null
$task = 'BezHandsSignedInTest'
try {
    Push-Location (Join-Path $PSScriptRoot '..\..\go-shellmcp')
    foreach ($name in 'osuser', 'shell') {
        go test -c -o (Join-Path $dir "$name.exe") "./internal/$name"
        if ($LASTEXITCODE -ne 0) { throw "go test -c $name failed" }
    }
    Pop-Location
    @"
set BEZHANDS_TEST_SIGNED_IN=1
cd /d "$dir"
osuser.exe -test.v > out.txt 2>&1
if errorlevel 1 goto failed
shell.exe -test.v -test.run SignedIn >> out.txt 2>&1
if errorlevel 1 goto failed
echo passed> result.txt
exit /b 0
:failed
echo failed> result.txt
"@ | Set-Content -Path (Join-Path $dir 'run.cmd') -Encoding ASCII
    $action = New-ScheduledTaskAction -Execute 'cmd.exe' -Argument "/C `"$dir\run.cmd`""
    $principal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -RunLevel Highest
    Register-ScheduledTask -TaskName $task -Action $action -Principal $principal -Force | Out-Null
    Start-ScheduledTask -TaskName $task
    $result = Join-Path $dir 'result.txt'
    for ($i = 0; $i -lt 60 -and -not (Test-Path $result); $i++) { Start-Sleep -Seconds 1 }
    Get-Content (Join-Path $dir 'out.txt')
    if (-not (Test-Path $result) -or (Get-Content $result).Trim() -ne 'passed') { throw 'The signed-in user tests failed.' }
} finally {
    Unregister-ScheduledTask -TaskName $task -Confirm:$false -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $dir -ErrorAction SilentlyContinue
}
