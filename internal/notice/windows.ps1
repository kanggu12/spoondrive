# Shows a notification of Windows and writes "pressed" when somebody presses it. Windows PowerShell
# cannot hear that by itself, so a few lines of C# do. They are compiled in memory, and nothing is installed.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
# Left alone, PowerShell writes errors for another PowerShell.
trap { [Console]::Error.WriteLine($_.Exception.Message); exit 1 }
$say = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%NOTICE%')) | ConvertFrom-Json
# Windows shows a name and a picture only for programs that it knows. This is the entry of one user.
$folder = Join-Path $env:LOCALAPPDATA 'spoondrive'
$picture = Join-Path $folder 'icon.png'
$null = New-Item -ItemType Directory -Force $folder
[IO.File]::WriteAllBytes($picture, [Convert]::FromBase64String($say.icon))
$key = 'HKCU:\Software\Classes\AppUserModelId\spoondrive'
$null = New-Item -Force $key
$null = New-ItemProperty $key DisplayName -Value 'spoondrive' -Force
$null = New-ItemProperty $key IconUri -Value $picture -Force
$code = @'
using System; using System.Threading; using Windows.Data.Xml.Dom; using Windows.UI.Notifications;
public static class Notice {
  public static string Show(string title, string text, string button, string tag, bool quiet) {
    var d = new XmlDocument();
    d.LoadXml("<toast duration=\"long\"><visual><binding template=\"ToastGeneric\"><text/><text/></binding></visual><actions><action arguments=\"yes\" content=\"\"/></actions></toast>");
    var lines = d.GetElementsByTagName("text");
    lines.Item(0).AppendChild(d.CreateTextNode(title));
    lines.Item(1).AppendChild(d.CreateTextNode(text));
    if (string.IsNullOrEmpty(button)) d.DocumentElement.RemoveChild(d.GetElementsByTagName("actions").Item(0));
    else ((XmlElement)d.GetElementsByTagName("action").Item(0)).SetAttribute("content", button);
    var t = new ToastNotification(d);
    t.Tag = tag.Length > 64 ? tag.Substring(0, 64) : tag;
    t.SuppressPopup = quiet;
    var done = new ManualResetEvent(false);
    var said = "nothing";
    t.Activated += (s, e) => { said = "pressed"; done.Set(); };
    // When its time is over it goes to the list of Windows, and can still be pressed there.
    t.Dismissed += (s, e) => { if (e.Reason == ToastDismissalReason.UserCanceled) { said = "dismissed"; done.Set(); } };
    t.Failed += (s, e) => { said = "failed: " + e.ErrorCode.Message; done.Set(); };
    var n = ToastNotificationManager.CreateToastNotifier("spoondrive");
    n.Show(t);
    // Before the first one Windows does not know the program, and this fails.
    try { if (n.Setting != NotificationSetting.Enabled) return "off"; } catch (Exception) { }
    // The input ends when nobody has to press any more.
    var wait = new Thread(() => { try { while (Console.In.Read() >= 0) { } } catch (Exception) { } done.Set(); });
    wait.IsBackground = true;
    wait.Start();
    done.WaitOne();
    // It is gone already when somebody pressed it.
    try { n.Hide(t); } catch (Exception) { }
    return said;
  }
}
'@
$here = [Runtime.InteropServices.RuntimeEnvironment]::GetRuntimeDirectory()
$known = Join-Path $env:windir 'System32\WinMetadata'
$options = New-Object CodeDom.Compiler.CompilerParameters
$options.GenerateInMemory = $true
$options.ReferencedAssemblies.AddRange([string[]]("$known\Windows.UI.winmd", "$known\Windows.Data.winmd", "$known\Windows.Foundation.winmd",
    "${here}System.Runtime.dll", "${here}System.Runtime.InteropServices.WindowsRuntime.dll", "${here}System.Runtime.WindowsRuntime.dll"))
$made = (New-Object Microsoft.CSharp.CSharpCodeProvider).CompileAssemblyFromSource($options, $code)
if ($made.Errors.HasErrors) { throw ($made.Errors | Select-Object -First 1).ErrorText }
$said = $made.CompiledAssembly.GetType('Notice')::Show($say.title, $say.text, $say.button, $say.tag, $say.quiet)
if ($said -eq 'off') { throw 'notifications are turned off in the settings of Windows' }
if ($said -like 'failed*') { throw "Windows did not show the notification, $said" }
[Console]::Out.Write($said)
