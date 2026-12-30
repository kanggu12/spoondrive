# Has Explorer read a folder of a Linux on this Windows again, in the windows that show it. Windows itself hears nothing of what changes
# there. It reads one line after the other: "windows" asks for the folders that Explorer shows, "again" and a path names one of them, and
# "goes" has two paths with a tab between them, for the windows on the first one to go to the second.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$plain = New-Object Text.UTF8Encoding $false
$wrong = New-Object IO.StreamWriter([Console]::OpenStandardError(), $plain)
trap { $wrong.WriteLine($_.Exception.Message); $wrong.Flush(); exit 1 }
$in = New-Object IO.StreamReader([Console]::OpenStandardInput(), $plain)
$out = New-Object IO.StreamWriter([Console]::OpenStandardOutput(), $plain)
$out.AutoFlush = $true
# Two functions of Windows, without a compiler: that one would take a second, and write files.
$domain = [AppDomain]::CurrentDomain.DefineDynamicAssembly((New-Object Reflection.AssemblyName 'spoondrive'), 'Run')
$type = $domain.DefineDynamicModule('spoondrive').DefineType('Shell', 'Public,Class')
function Import($name, $returns, $takes) {
    $type.DefinePInvokeMethod($name, 'shell32.dll', 'Public,Static,PinvokeImpl', 'Standard', $returns, $takes, 'Winapi', 'Unicode').SetImplementationFlags('PreserveSig')
}
Import 'SHChangeNotify' ([void]) ([Type[]]([int], [uint32], [IntPtr], [IntPtr]))
Import 'SHGetIDListFromObject' ([int]) ([Type[]]([IntPtr], [IntPtr].MakeByRefType()))
$native = $type.CreateType()
$memory = [Runtime.InteropServices.Marshal]
$shell = New-Object -ComObject Shell.Application
# A tab is one of these too. One that closes at this moment has no folder any more.
function Folders { foreach ($w in $shell.Windows()) { try { $f = $w.Document.Folder.Self; if ($f.Path -like '\\*') { $f } } catch { } } }
$out.WriteLine('ready')
while ($null -ne ($line = $in.ReadLine())) {
    if ($line -eq 'windows') {
        $out.WriteLine((ConvertTo-Json -Compress -InputObject @(Folders | ForEach-Object { $_.Path } | Select-Object -Unique)))
        continue
    }
    if ($line.StartsWith('goes ')) {
        $from, $to = $line.Substring('goes '.Length).Split("`t")
        foreach ($w in $shell.Windows()) { try { if ($w.Document.Folder.Self.Path -ceq $from) { $w.Navigate2($to) } } catch { } }
        $out.WriteLine('told')
        continue
    }
    $path = $line.Substring('again '.Length)
    foreach ($f in @(Folders | Where-Object { $_.Path -ceq $path })) {
        # The shell has more than one name for a folder of Linux, and a window hears only of the one that it has itself. A path becomes another.
        $id = [IntPtr]::Zero
        $itself = $memory::GetIUnknownForObject($f)
        $failed = $native::SHGetIDListFromObject($itself, [ref]$id)
        $null = $memory::Release($itself)
        if ($failed -ne 0) { continue }
        # What is in the folder is another, and nobody waits for those who listen.
        $native::SHChangeNotify(0x1000, 0x3000, $id, [IntPtr]::Zero)
        $memory::FreeCoTaskMem($id)
    }
    $out.WriteLine('told')
}
