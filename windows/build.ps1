# Produces the helper against stock .NET Framework 4.8 assemblies; no NuGet or restore is involved.
param([Parameter(Mandatory = $true)][string] $Output)
$ErrorActionPreference = 'Stop'
$sdkLine = dotnet --list-sdks | Where-Object { $_ -match '^9\.0\.201 \[' } | Select-Object -First 1
if (!$sdkLine) { throw 'Build requires the local .NET SDK 9.0.201.' }
$sdkRoot = ($sdkLine -replace '^9\.0\.201 \[', '').TrimEnd(']')
$csc = Join-Path (Join-Path $sdkRoot '9.0.201') 'Roslyn/bincore/csc.dll'
$reference = Join-Path ${env:ProgramFiles(x86)} 'Reference Assemblies/Microsoft/Framework/.NETFramework/v4.8'
if (!(Test-Path -LiteralPath $csc) -or !(Test-Path -LiteralPath $reference)) { throw 'Required local compiler or .NET Framework 4.8 references were not found.' }
$outputPath = [IO.Path]::GetFullPath($Output)
[void][IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($outputPath))
$references = 'mscorlib','System','System.Core','System.Drawing','System.Windows.Forms','System.Web.Extensions' |
    ForEach-Object { '/reference:' + (Join-Path $reference "$_.dll") }
& dotnet $csc /nologo /noconfig /nostdlib+ /deterministic+ /optimize+ /target:winexe /platform:anycpu /codepage:65001 "/pathmap:$PSScriptRoot=/src" "/out:$outputPath" @references (Join-Path $PSScriptRoot 'SwornCardKimiSetup.cs')
if ($LASTEXITCODE) { throw 'Windows setup build failed.' }
