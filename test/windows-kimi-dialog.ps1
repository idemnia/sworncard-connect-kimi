$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @'
using System;
using System.Text;
using System.Runtime.InteropServices;
public static class KimiDialogNative {
  public delegate bool EnumWindowsProc(IntPtr hwnd, IntPtr parameter);
  [DllImport("user32.dll")] public static extern bool EnumChildWindows(IntPtr parent, EnumWindowsProc callback, IntPtr parameter);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetClassName(IntPtr hwnd, StringBuilder text, int length);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetWindowText(IntPtr hwnd, StringBuilder text, int length);
  [DllImport("user32.dll")] public static extern int GetWindowLong(IntPtr hwnd, int index);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern IntPtr SendMessageTimeout(IntPtr hwnd, uint msg, IntPtr w, string l, uint flags, uint ms, out IntPtr result);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr hwnd, uint msg, IntPtr w, IntPtr l);
}
'@

$root = Join-Path $env:USERPROFILE ('SwornCardKimiDialogTest-' + [Guid]::NewGuid().ToString('N'))
$exe = Join-Path $env:TEMP ('SwornCardKimiSetup-' + [Guid]::NewGuid().ToString('N') + '.exe')
$oldHome = $env:KIMI_CODE_HOME
$dialog = $null
function Wait-For([scriptblock] $condition, [string] $description) {
  $deadline = [DateTime]::UtcNow.AddSeconds(30)
  do { $value = & $condition; if ($value) { return $value }; Start-Sleep -Milliseconds 100 } while ([DateTime]::UtcNow -lt $deadline)
  throw "Timed out waiting for $description"
}
function Window-Text([IntPtr] $hwnd) { $buffer = [Text.StringBuilder]::new(1024); [void][KimiDialogNative]::GetWindowText($hwnd, $buffer, $buffer.Capacity); return $buffer.ToString() }
function Window-Class([IntPtr] $hwnd) { $buffer = [Text.StringBuilder]::new(256); [void][KimiDialogNative]::GetClassName($hwnd, $buffer, $buffer.Capacity); return $buffer.ToString() }
function Children([IntPtr] $parent) {
  $items = [Collections.Generic.List[IntPtr]]::new()
  $callback = [KimiDialogNative+EnumWindowsProc]{ param($hwnd, $ignored) $items.Add($hwnd); return $true }
  if (![KimiDialogNative]::EnumChildWindows($parent, $callback, [IntPtr]::Zero)) { throw 'Could not enumerate dialog controls' }
  return $items.ToArray()
}
function Password-Field([IntPtr] $parent) {
  foreach ($child in (Children $parent)) { if ((Window-Class $child) -like 'WindowsForms*.EDIT.*' -and (([KimiDialogNative]::GetWindowLong($child, -16) -band 0x20) -ne 0)) { return $child } }
}
function Button([IntPtr] $parent, [string] $text) {
  foreach ($child in (Children $parent)) { if ((Window-Class $child) -like 'WindowsForms*.BUTTON.*' -and (Window-Text $child) -eq $text) { return $child } }
}
function Has-Text([IntPtr] $parent, [string] $fragment) {
  foreach ($child in (Children $parent)) { if ((Window-Text $child) -like ('*' + $fragment + '*')) { return $true } }
  return $false
}
function Click([IntPtr] $hwnd) { if (![KimiDialogNative]::PostMessage($hwnd, 0x00F5, [IntPtr]::Zero, [IntPtr]::Zero)) { throw 'Dialog button click failed' } }
function Set-Field([IntPtr] $hwnd, [string] $value) {
  $result = [IntPtr]::Zero
  if ([KimiDialogNative]::SendMessageTimeout($hwnd, 0x000C, [IntPtr]::Zero, $value, 2, 3000, [ref]$result) -eq [IntPtr]::Zero) { throw 'Dialog password field rejected synthetic input' }
}
function Open-Dialog {
  $script:dialog = Start-Process -FilePath $exe -PassThru
  return Wait-For { $dialog.Refresh(); if ($dialog.HasExited) { throw "Dialog exited with $($dialog.ExitCode)" }; if ($dialog.MainWindowHandle -ne 0) { [IntPtr]$dialog.MainWindowHandle } } 'masked setup dialog'
}
function New-Part { $bytes = [byte[]]::new(32); [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($bytes); return [Convert]::ToBase64String($bytes).TrimEnd('=').Replace('+','-').Replace('/','_') }

try {
  New-Item -ItemType Directory -Path $root | Out-Null
  $acl = Get-Acl $root; $acl.SetAccessRuleProtection($true, $false)
  $acl.SetOwner([Security.Principal.WindowsIdentity]::GetCurrent().User)
  $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new([Security.Principal.WindowsIdentity]::GetCurrent().User, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow'))
  Set-Acl $root $acl
  $env:KIMI_CODE_HOME = Join-Path $root '.kimi-code'
  & (Join-Path $PSScriptRoot '../windows/build.ps1') -Output $exe
  if ($LASTEXITCODE) { throw 'Build did not produce the dialog helper' }
  $window = Open-Dialog
  $field = Wait-For { Password-Field $window } 'masked password field'
  $token = 'scpat1.' + 'pc_' + (New-Part) + '.' + (New-Part)
  Set-Field $field $token
  Click (Wait-For { Button $window 'Сохранить' } 'save button')
  $done = Wait-For { Button $window 'Готово' } 'successful synthetic save'
  if (!(Has-Text $window 'Проверь подключение и покажи, какие сервисы доступны через SwornCard.')) { throw 'Successful dialog does not show the required first action' }
  $config = Join-Path $env:KIMI_CODE_HOME 'mcp.json'
  if (!(Test-Path -LiteralPath $config) -or !(Get-Content -Raw -LiteralPath $config | ConvertFrom-Json).mcpServers.SwornCard) { throw 'Expected personal SwornCard mcp.json entry was not saved' }
  Click $done
  if (!$dialog.WaitForExit(5000) -or $dialog.ExitCode -ne 0) { throw 'Saved dialog did not exit successfully' }
  $beforeCancel = (Get-FileHash -LiteralPath $config).Hash
  $window = Open-Dialog
  Click (Wait-For { Button $window 'Отмена' } 'cancel button')
  if (!$dialog.WaitForExit(5000) -or $dialog.ExitCode -ne 1) { throw 'Cancelled dialog did not exit as cancellation' }
  if ((Get-FileHash -LiteralPath $config).Hash -ne $beforeCancel) { throw 'Cancellation changed mcp.json' }
  Write-Host 'Windows Kimi masked-dialog smoke passed: synthetic save and cancellation; no secret output.'
} finally {
  if ($dialog -and !$dialog.HasExited) { $dialog.Kill() }
  $env:KIMI_CODE_HOME = $oldHome
  if (Test-Path -LiteralPath $exe) { Remove-Item -LiteralPath $exe -Force }
  if (Test-Path -LiteralPath $root) { Remove-Item -LiteralPath $root -Recurse -Force }
}
