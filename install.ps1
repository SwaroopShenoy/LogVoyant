# Installs the latest LogVoyant release, or $env:VERSION (for example v0.1.0).
#   irm https://raw.githubusercontent.com/SwaroopShenoy/LogVoyant/main/install.ps1 | iex
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $repo = 'SwaroopShenoy/LogVoyant'
    $dir = if ($env:INSTALL_DIR) { $env:INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\logvoyant' }
    $machine = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    $arch = switch ($machine) {
        'AMD64' { 'amd64' }
        'ARM64' { 'arm64' }
        default { throw "unsupported processor $machine" }
    }

    $base = $env:BASE_URL
    if (-not $base) {
        $version = $env:VERSION
        if (-not $version) {
            $version = (Invoke-RestMethod "https://api.github.com/repos/$repo/releases/latest").tag_name
        }
        $base = "https://github.com/$repo/releases/download/$version"
    }
    $name = "logvoyant-windows-$arch.zip"

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ([Guid]::NewGuid().ToString())
    New-Item -ItemType Directory $tmp | Out-Null
    try {
        Invoke-WebRequest "$base/$name" -OutFile "$tmp\$name" -UseBasicParsing
        Invoke-WebRequest "$base/checksums.txt" -OutFile "$tmp\checksums.txt" -UseBasicParsing
        $line = Get-Content "$tmp\checksums.txt" | Where-Object { ($_ -split '\s+')[1] -eq $name }
        if (-not $line -or ($line -split '\s+')[0] -ne (Get-FileHash "$tmp\$name" -Algorithm SHA256).Hash) {
            throw "checksum mismatch for $name"
        }
        Expand-Archive "$tmp\$name" -DestinationPath "$tmp\out"
        New-Item -ItemType Directory -Force $dir | Out-Null
        $target = Join-Path $dir 'logvoyant.exe'
        # A running exe cannot be overwritten, but it can be renamed.
        if (Test-Path $target) {
            Remove-Item "$target.old" -Force -ErrorAction SilentlyContinue
            Move-Item $target "$target.old" -Force
        }
        Move-Item "$tmp\out\logvoyant.exe" $target
        Write-Host "Installed $(& $target version) to $target"

        $path = [Environment]::GetEnvironmentVariable('Path', 'User')
        if (-not $env:INSTALL_DIR -and ($path -split ';') -notcontains $dir) {
            [Environment]::SetEnvironmentVariable('Path', "$path;$dir", 'User')
            Write-Host "Added $dir to your PATH. Open a new terminal to use it."
        }
    }
    finally {
        Remove-Item -Recurse -Force $tmp
    }
}
