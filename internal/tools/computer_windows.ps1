$ErrorActionPreference = 'Stop'
$ask = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($given)) | ConvertFrom-Json
$step = $ask.step
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class Screen1 {
  [StructLayout(LayoutKind.Sequential)] public struct Point { public int X; public int Y; }
  [StructLayout(LayoutKind.Sequential)] struct Key { public ushort Code; public ushort Scan; public uint Flags; public uint Time; public IntPtr Extra; }
  [StructLayout(LayoutKind.Sequential)] struct Mouse { public int X; public int Y; public uint Data; public uint Flags; public uint Time; public IntPtr Extra; }
  [StructLayout(LayoutKind.Explicit)] struct Either { [FieldOffset(0)] public Mouse M; [FieldOffset(0)] public Key K; }
  [StructLayout(LayoutKind.Sequential)] struct Input { public uint Kind; public Either What; }
  [DllImport("user32.dll")] static extern bool SetProcessDPIAware();
  [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
  // Each screen may have a scale of its own; places are then in real dots on
  // every one. Windows before 2016 knows one scale for all.
  public static void RealDots() { SetProcessDPIAware(); try { SetThreadDpiAwarenessContext(new IntPtr(-4)); } catch (EntryPointNotFoundException) { } }
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] static extern IntPtr WindowFromPoint(Point p);
  [DllImport("user32.dll")] static extern IntPtr GetAncestor(IntPtr window, uint which);
  [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr window, out uint pid);
  [DllImport("user32.dll", SetLastError = true)] static extern uint SendInput(uint count, Input[] inputs, int size);
  public static uint Owner(IntPtr window) { uint pid; GetWindowThreadProcessId(window, out pid); return pid; }
  public static IntPtr At(int x, int y) { Point p; p.X = x; p.Y = y; return GetAncestor(WindowFromPoint(p), 2); }
  static void Send(Input input) {
    if (SendInput(1, new Input[] { input }, Marshal.SizeOf(typeof(Input))) != 1) throw new Exception("Windows did not take the step; the window in front may belong to an administrator's program");
  }
  public static void Button(uint flags, int data) { Input i = new Input(); i.Kind = 0; i.What.M.Flags = flags; i.What.M.Data = unchecked((uint)data); Send(i); }
  public static void Press(ushort code, bool up) { Input i = new Input(); i.Kind = 1; i.What.K.Code = code; i.What.K.Flags = (up ? 2u : 0u) | ((code >= 0x21 && code <= 0x28) || code == 0x2E ? 1u : 0u); Send(i); }
  public static void Letter(char letter) {
    foreach (uint flags in new uint[] { 4u, 6u }) { Input i = new Input(); i.Kind = 1; i.What.K.Scan = letter; i.What.K.Flags = flags; Send(i); }
  }
}
'@
[Screen1]::RealDots()
$out = @{}
function Click($down, $up) { [Screen1]::Button($down, 0); Start-Sleep -Milliseconds 20; [Screen1]::Button($up, 0); Start-Sleep -Milliseconds 60 }
function Go($x, $y) { [void][Screen1]::SetCursorPos([int]$x, [int]$y); Start-Sleep -Milliseconds 40 }
switch ($ask.do) {
  'ready' {
    $out.areas = @([System.Windows.Forms.Screen]::AllScreens | Sort-Object { -not $_.Primary } | ForEach-Object { @{ x = $_.Bounds.X; y = $_.Bounds.Y; width = $_.Bounds.Width; height = $_.Bounds.Height } })
  }
  'picture' {
    $size = New-Object System.Drawing.Rectangle $ask.area.X, $ask.area.Y, $ask.area.Width, $ask.area.Height
    $picture = New-Object System.Drawing.Bitmap $size.Width, $size.Height
    $canvas = [System.Drawing.Graphics]::FromImage($picture)
    $canvas.CopyFromScreen($size.Location, [System.Drawing.Point]::Empty, $size.Size)
    $picture.Save($ask.file, [System.Drawing.Imaging.ImageFormat]::Png)
    $canvas.Dispose(); $picture.Dispose()
  }
  'words' {
    Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes, UIAutomationClientsideProviders
    # Without these, older apps are only nameless panes.
    $sides = [AppDomain]::CurrentDomain.GetAssemblies() | Where-Object { $_.GetName().Name -eq 'UIAutomationClientsideProviders' } | Select-Object -First 1
    # The first try always fails under PowerShell, whose own calls have no name to look up.
    try { [System.Windows.Automation.ClientSettings]::RegisterClientSideProviderAssembly($sides.GetName()) }
    catch { [System.Windows.Automation.ClientSettings]::RegisterClientSideProviderAssembly($sides.GetName()) }
    $auto = [System.Windows.Automation.AutomationElement]
    $value = [System.Windows.Automation.ValuePattern]
    $kinds = @{ Button = 'button'; SplitButton = 'button'; ComboBox = 'list'; CheckBox = 'checkbox'; RadioButton = 'choice'; Edit = 'field'; Document = 'field'; Text = 'text'; Hyperlink = 'link'; Image = 'picture'; MenuItem = 'menu item'; Slider = 'slider'; Spinner = 'stepper'; TabItem = 'tab'; ListItem = 'row'; TreeItem = 'row'; DataItem = 'row'; HeaderItem = 'cell' }
    $cache = New-Object System.Windows.Automation.CacheRequest
    foreach ($part in $auto::NameProperty, $auto::ControlTypeProperty, $auto::BoundingRectangleProperty, $auto::IsPasswordProperty, $value::ValueProperty) { $cache.Add($part) }
    $cache.Add($value::Pattern)
    $shown = New-Object System.Windows.Automation.PropertyCondition $auto::IsOffscreenProperty, $false
    $words = New-Object System.Collections.ArrayList
    $window = $auto::FromHandle([Screen1]::GetForegroundWindow())
    $using = $cache.Activate()
    # Some apps build their words only once they are asked for.
    foreach ($look in 1..3) {
      $found = $window.FindAll([System.Windows.Automation.TreeScope]::Descendants, $shown)
      if ($found.Count -gt 5) { break }
      Start-Sleep -Milliseconds 400
    }
    $using.Dispose()
    foreach ($one in $found) {
      if ($words.Count -ge $ask.most) { break }
      $kind = $kinds[($one.Cached.ControlType.ProgrammaticName -replace '^ControlType\.', '')]
      $box = $one.Cached.BoundingRectangle
      if (-not $kind -or $box.IsEmpty -or $box.Width -le 0) { continue }
      $holds = ''
      if ($one.Cached.IsPassword) { $kind = 'password field' }
      elseif ($kind -ne 'text') { $holds = [string]$one.GetCachedPropertyValue($value::ValueProperty) }
      $name = ([string]$one.Cached.Name -replace '\s+', ' ').Trim()
      $holds = ($holds -replace '\s+', ' ').Trim()
      if (-not $name -and -not $holds -and $kind -notmatch 'field') { continue }
      [void]$words.Add(@{ kind = $kind; name = $name.Substring(0, [Math]::Min(200, $name.Length)); value = $holds.Substring(0, [Math]::Min(200, $holds.Length)); x = $box.X + $box.Width / 2; y = $box.Y + $box.Height / 2 })
    }
    $out.words = @($words)
  }
  { $_ -in 'picture', 'windows' } {
    $front = [Screen1]::Owner([Screen1]::GetForegroundWindow())
    $open = @(Get-Process | Where-Object { $_.MainWindowTitle } | Sort-Object { $_.Id -ne $front } | Select-Object -First 30)
    $out.windows = @($open | ForEach-Object { '- ' + $_.ProcessName + ': ' + $_.MainWindowTitle })
    $out.apps = @($open | ForEach-Object { $_.ProcessName })
  }
  'where' {
    $above = @{}
    $next = [int]$ask.pid
    for ($i = 0; $i -lt 32 -and $next -gt 4; $i++) {
      $above[$next] = $true
      $process = Get-CimInstance Win32_Process -Filter "ProcessId=$next"
      if (-not $process) { break }
      $next = [int]$process.ParentProcessId
    }
    $found = @()
    if ($null -ne $step.x) { $found += [Screen1]::At([int]$step.x, [int]$step.y) }
    if ($null -ne $step.to_x) { $found += [Screen1]::At([int]$step.to_x, [int]$step.to_y) }
    if (-not $found.Count) { $found = @([Screen1]::GetForegroundWindow()) }
    $out.programs = @()
    $theirs = '^(WindowsTerminal|OpenConsole|conhost|cmd|powershell|pwsh|mrcode|wezterm-gui|alacritty|mintty|hyper|tabby|warp|rio|wt)$'
    foreach ($window in $found) {
      $owner = [int][Screen1]::Owner($window)
      $process = Get-Process -Id $owner -ErrorAction SilentlyContinue
      $program = if ($process) { $process.ProcessName } else { '' }
      $out.programs += $program
      # The desktop itself starts every program, so it is never Mr. Code's terminal.
      $out.host = $program -match $theirs -or ($above.ContainsKey($owner) -and $program -ne 'explorer')
      if ($out.host -or -not $program) { break }
    }
  }
  'open' {
    # Only what the Start menu holds: a name alone could be any program.
    $apps = @(Get-StartApps | Where-Object { $_.Name -eq $step.text })
    if (-not $apps.Count) { $apps = @(Get-StartApps | Where-Object { $_.Name -like ('*' + [WildcardPattern]::Escape($step.text) + '*') }) }
    if (-not $apps.Count) { throw ('no app is called ' + $step.text + ' in the Start menu') }
    Start-Process ('shell:AppsFolder\' + $apps[0].AppID)
  }
  'move' { Go $step.x $step.y }
  'click' { Go $step.x $step.y; Click 2 4 }
  'right_click' { Go $step.x $step.y; Click 8 16 }
  'double_click' { Go $step.x $step.y; Click 2 4; Click 2 4 }
  'drag' {
    Go $step.x $step.y; [Screen1]::Button(2, 0)
    for ($i = 1; $i -le 10; $i++) { Go ($step.x + ($step.to_x - $step.x) * $i / 10) ($step.y + ($step.to_y - $step.y) * $i / 10) }
    [Screen1]::Button(4, 0)
  }
  'scroll' {
    if ($null -ne $step.x) { Go $step.x $step.y }
    $turn = if ($step.text -eq 'up') { 120 } else { -120 }
    for ($i = 0; $i -lt 8; $i++) { [Screen1]::Button(0x800, $turn); Start-Sleep -Milliseconds 20 }
  }
  'press' {
    $keys = @($ask.keys)
    foreach ($key in $keys) { [Screen1]::Press([uint16]$key, $false) }
    [array]::Reverse($keys)
    foreach ($key in $keys) { [Screen1]::Press([uint16]$key, $true) }
  }
  'type' {
    foreach ($letter in ($step.text -replace "`r`n", "`n").ToCharArray()) {
      if ($letter -eq "`n") { [Screen1]::Press(13, $false); [Screen1]::Press(13, $true) }
      elseif ($letter -eq "`t") { [Screen1]::Press(9, $false); [Screen1]::Press(9, $true) }
      else { [Screen1]::Letter($letter) }
      Start-Sleep -Milliseconds 5
    }
  }
}
[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes(($out | ConvertTo-Json -Compress -Depth 4)))
