$ErrorActionPreference = 'Stop'
$root = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$sdkLine = dotnet --list-sdks | Where-Object { $_ -match '^9\.0\.201 \[' } | Select-Object -First 1
if (!$sdkLine) { throw 'Tests require the local .NET SDK 9.0.201.' }
$sdkRoot = ($sdkLine -replace '^9\.0\.201 \[', '').TrimEnd(']')
$csc = Join-Path (Join-Path $sdkRoot '9.0.201') 'Roslyn/bincore/csc.dll'
$reference = Join-Path ${env:ProgramFiles(x86)} 'Reference Assemblies/Microsoft/Framework/.NETFramework/v4.8'
if (!(Test-Path $csc) -or !(Test-Path $reference)) { throw 'Required local compiler or .NET Framework 4.8 references were not found.' }
$out = Join-Path $env:TEMP ('SwornCardKimiSetupTests-' + [Guid]::NewGuid().ToString('N') + '.exe')
$refs = 'mscorlib','System','System.Core','System.Drawing','System.Windows.Forms','System.Web.Extensions' | ForEach-Object { '/reference:' + (Join-Path $reference "$_.dll") }
try {
    & dotnet $csc /nologo /noconfig /nostdlib+ /deterministic+ /optimize+ /target:exe /platform:anycpu /codepage:65001 "/pathmap:$root=/src" "/out:$out" /main:KimiSetupTests @refs (Join-Path $root 'windows/SwornCardKimiSetup.cs') (Join-Path $PSScriptRoot 'windows_kimi_setup_tests.cs')
    if ($LASTEXITCODE) { throw 'Windows Kimi setup test build failed.' }
    & $out
    if ($LASTEXITCODE) { throw 'Windows Kimi setup tests failed.' }
} finally { if (Test-Path $out) { Remove-Item -LiteralPath $out -Force } }
