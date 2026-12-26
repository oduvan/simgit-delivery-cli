# Installs delivery, the CLI of the game Delivery, on Windows. Typed again, the same line brings it up to
# date:
#
#   irm https://delivery.simgit.io/cli/install.ps1 | iex
#
# It puts one file, the program, into %LOCALAPPDATA%\Programs\delivery, and changes nothing else on your
# machine. In DELIVERY_BIN you can name another folder, and in DELIVERY_SERVER another server of the game.
# It never asks for more rights than you have. On Linux and on a Mac it is install.sh.
#
# All of it stands between two braces. So when only a part of this script arrives, nothing happens. It never
# calls exit, because that would close the window it is typed in.
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue' # with it, a download takes many times longer
    function Stop-Here($why) { throw "delivery was not installed: $why" }

    $home_ = 'https://delivery.simgit.io'
    $server = if ($env:DELIVERY_SERVER) { $env:DELIVERY_SERVER.TrimEnd('/') } else { $home_ }
    if ($server -notmatch '://') { $server = "https://$server" } # without it, the open line is taken
    $folder = if ($env:DELIVERY_BIN) { $env:DELIVERY_BIN } else { Join-Path $env:LOCALAPPDATA 'Programs\delivery' }
    # Older versions of Windows do not offer it by themselves.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $kind = [string][Runtime.InteropServices.RuntimeInformation]::OSArchitecture
    $arch = switch ($kind) { 'X64' { 'amd64' } 'Arm64' { 'arm64' } default { Stop-Here "there is no delivery for a processor of the kind $kind" } }
    $file = "delivery-windows-$arch.exe"

    if (Test-Path -LiteralPath $folder -PathType Leaf) { Stop-Here "$folder is a file, and not a folder" }
    # New-Item would say nothing when a drive does not exist or cannot be written to.
    try {
        $folder = [IO.Directory]::CreateDirectory($ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($folder)).FullName
    } catch { Stop-Here "the folder $folder cannot be made: $($_.Exception.GetBaseException().Message)" }
    $program = Join-Path $folder 'delivery.exe'
    if (Test-Path -LiteralPath $program -PathType Container) { Stop-Here "$program is a folder, so the program cannot have this name" }
    # Every program of ours holds the name of its repository.
    if ((Test-Path -LiteralPath $program) -and -not [IO.File]::ReadAllText($program, [Text.Encoding]::ASCII).Contains('simgit-delivery-cli')) {
        Stop-Here "$program is another program, and it stays. Name another folder in DELIVERY_BIN"
    }
    # What comes is checked next to its place. Only the last step gives it its name, so an older program is
    # there and works until then.
    $new = Join-Path $folder ('new-' + [guid]::NewGuid().ToString('N') + '.exe')
    try {
        Write-Host "Downloading delivery for windows/$arch from $server"
        try {
            $sums = [string](Invoke-WebRequest -UseBasicParsing "$server/cli/sha256sums").Content
        } catch { Stop-Here "the download from $server did not work: $($_.Exception.Message)" }
        $want = ''
        foreach ($line in $sums -split "`n") {
            $sum, $name = $line.Trim() -split '\s+', 2
            if ($name -eq $file) { $want = $sum }
        }
        if (-not $want) { Stop-Here "$server has no delivery for windows/$arch" }
        try {
            Invoke-WebRequest -UseBasicParsing "$server/cli/$file" -OutFile $new
        } catch { Stop-Here "the download from $server did not work: $($_.Exception.Message)" }
        # The PowerShell of Windows does not find Get-FileHash when a newer PowerShell started it.
        $got = [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash([IO.File]::ReadAllBytes($new))) -replace '-', ''
        if ($got -ne $want) { Stop-Here 'what arrived is not what the server has. Try again' }
        try {
            Move-Item -LiteralPath $new -Destination $program -Force
        } catch { Stop-Here "it could not be put into $folder. When delivery is running, end it and try again: $($_.Exception.Message)" }
    } finally {
        Remove-Item -LiteralPath $new -Force -ErrorAction SilentlyContinue
    }
    Write-Host "Installed as $program"

    if (($env:PATH -split [IO.Path]::PathSeparator) -notcontains $folder) {
        Write-Host 'Your terminal does not look for programs in this folder yet. Type this line, and then open a new terminal:'
        $quoted = [Management.Automation.Language.CodeGeneration]::EscapeSingleQuotedStringContent($folder)
        Write-Host "  [Environment]::SetEnvironmentVariable('Path', [Environment]::GetEnvironmentVariable('Path', 'User') + ';$quoted', 'User')"
    }
    $login = if ($server -eq $home_) { 'delivery login' } else { "delivery login --server $server" }
    Write-Host "Next, make an access key in Settings on $server, and type: $login"
}
