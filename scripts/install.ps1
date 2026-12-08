# Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
#
# WSO2 LLC. licenses this file to you under the Apache License,
# Version 2.0 (the "License"); you may not use this file except
# in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

<#
.SYNOPSIS
Installs the choreo shell on Windows.

.DESCRIPTION
Downloads the published archive for this machine, verifies it against the
checksum file published beside it, and installs the binary under the Choreo state
root with its directory added to the per-user PATH and tab completion set up in
the PowerShell profile.

Nothing here needs administrator rights: no symbolic link is created, no machine
level environment variable is written, and no installer is registered. A run that
cannot verify what it downloaded installs nothing.

The artifact names, the checksum file, and the tag resolution this depends on are
documented in docs/reference/release-artifacts.md.

.PARAMETER Version
The release tag to install, such as v0.1.0. Defaults to the newest stable
release.

.EXAMPLE
iwr <install url> -useb | iex

.EXAMPLE
&([scriptblock]::Create((iwr <install url> -useb))) v0.1.0

.NOTES
Environment variables it reads:

  CHOREO_HOME                    State root to install into. Default ~\.choreo.
  CHOREO_CLI_PRERELEASE=true     Resolve the newest prerelease, not the newest
                               stable release.
  CHOREO_CLI_NO_PROFILE=1        Install without changing any environment
                               variable or setting up tab completion.
  CHOREO_REPLACE_OLD_CLI=1       Remove an earlier Choreo CLI found in the state
                               root without asking.
  CHOREO_NO_INPUT=1              Ask nothing; an earlier Choreo CLI then stops
                               the install unless CHOREO_REPLACE_OLD_CLI=1.
  CHOREO_CLI_RELEASE_BASE_URL    Where releases are downloaded from.
  CHOREO_CLI_RELEASE_API_URL
  CHOREO_CLI_POWERSHELL_PROFILE  The PowerShell profile tab completion is set up
                               in, in place of $PROFILE.
  CHOREO_CLI_TTY                 A file a question is answered from, in place of
                               the console.

  The last four are overridden by the tests; users have no reason to set them.
#>
param(
    [string] $Version
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
# Invoke-WebRequest on Windows PowerShell 5.1 renders a progress bar that
# throttles the download itself, badly enough to dominate the transfer time.
$ProgressPreference = 'SilentlyContinue'

$BlockName = 'choreo cli'

function Get-ReleaseBaseUrl {
    if ($env:CHOREO_CLI_RELEASE_BASE_URL) { return $env:CHOREO_CLI_RELEASE_BASE_URL }
    return 'https://github.com/wso2/wso2-cli/releases'
}

function Get-ReleaseApiUrl {
    if ($env:CHOREO_CLI_RELEASE_API_URL) { return $env:CHOREO_CLI_RELEASE_API_URL }
    return 'https://api.github.com/repos/wso2/wso2-cli/releases'
}

function Stop-WithError {
    param([string] $Message)
    # Written to the error stream and exited non-zero, so a script that pipes this
    # installer can tell a refusal from a success.
    [Console]::Error.WriteLine("error: $Message")
    exit 1
}

# Resolve-Architecture maps what Windows calls this machine onto the architecture
# names the release artifacts use.
#
# PROCESSOR_ARCHITEW6432 is read first: a 32-bit PowerShell on 64-bit Windows
# reports x86 in PROCESSOR_ARCHITECTURE and the real architecture only there, so
# reading the latter alone would install a 32-bit binary on a 64-bit machine.
function Resolve-Architecture {
    $machine = $env:PROCESSOR_ARCHITEW6432
    if (-not $machine) { $machine = $env:PROCESSOR_ARCHITECTURE }
    if (-not $machine) { Stop-WithError 'could not determine this machine''s architecture.' }

    switch ($machine.ToUpperInvariant()) {
        'AMD64' { return 'amd64' }
        'ARM64' { return 'arm64' }
        'X86' { return '386' }
        default {
            Stop-WithError "unsupported architecture: $machine. Supported: AMD64, ARM64, x86."
        }
    }
}

# Resolve-Version reports the release tag to install. An explicit argument wins.
# Otherwise the newest stable tag comes from the redirect on the release page's
# /latest, which needs no API token; the prerelease opt-in has to read the release
# listing instead, because /latest deliberately skips prereleases.
function Resolve-Version {
    param([string] $Requested)

    if ($Requested) { return $Requested }

    if ($env:CHOREO_CLI_PRERELEASE -eq 'true') {
        $url = Get-ReleaseApiUrl
        try {
            $releases = Invoke-RestMethod -Uri $url -UseBasicParsing
        } catch {
            Stop-WithError "could not read the release listing at ${url}: $($_.Exception.Message)"
        }
        # The listing is newest first, so the first prerelease in it is the newest.
        foreach ($release in $releases) {
            if ($release.prerelease) { return $release.tag_name }
        }
        Stop-WithError "no prerelease was found at $url."
    }

    $url = "$(Get-ReleaseBaseUrl)/latest"
    try {
        $response = Invoke-WebRequest -Uri $url -UseBasicParsing
    } catch {
        Stop-WithError "could not reach $url to find the newest release: $($_.Exception.Message)"
    }

    # The property that carries the URL after redirects differs between Windows
    # PowerShell and PowerShell 7, and this script supports both.
    $final = $null
    if ($response.BaseResponse.PSObject.Properties['ResponseUri']) {
        $final = $response.BaseResponse.ResponseUri
    }
    if (-not $final -and $response.BaseResponse.PSObject.Properties['RequestMessage']) {
        $final = $response.BaseResponse.RequestMessage.RequestUri
    }
    if (-not $final) { Stop-WithError "could not determine the latest release from $url." }

    $tag = ($final.AbsoluteUri.TrimEnd('/') -split '/')[-1]
    if (-not $tag -or $tag -eq 'latest') {
        Stop-WithError "could not determine the latest release from $url."
    }
    return $tag
}

# Assert-Checksum refuses anything whose SHA-256 does not match the checksum
# published beside it, before the archive is extracted.
#
# The published name is compared exactly rather than searched for: a name that
# merely ends with this archive's would otherwise supply the wrong digest and
# refuse a release that is perfectly good.
function Assert-Checksum {
    param([string] $ArchivePath, [string] $ChecksumPath, [string] $ArchiveName)

    $expected = $null
    foreach ($line in Get-Content -LiteralPath $ChecksumPath) {
        $fields = -split $line
        if ($fields.Count -lt 2) { continue }
        $name = $fields[1].TrimStart('*')
        if ($name -eq $ArchiveName) {
            $expected = $fields[0]
            break
        }
    }
    if (-not $expected) {
        Stop-WithError "checksums.txt does not list $ArchiveName, so the download cannot be verified."
    }

    $actual = (Get-FileHash -LiteralPath $ArchivePath -Algorithm SHA256).Hash
    # Hex case is not part of the value: Get-FileHash reports upper case and the
    # published file is lower case.
    if ($expected -ine $actual) {
        [Console]::Error.WriteLine("error: checksum mismatch for $ArchiveName")
        [Console]::Error.WriteLine("  expected $expected")
        [Console]::Error.WriteLine("  actual   $actual")
        Stop-WithError 'refusing to install an archive that failed verification.'
    }
    Write-Output 'Checksum verified.'
}

# Add-ToUserPath puts the binary directory on the per-user PATH, which needs no
# elevation, and on the current session's PATH so the command works without
# reopening the terminal.
#
# An entry that is already there is left alone rather than appended again.
function Add-ToUserPath {
    param([string] $Directory)

    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (-not $userPath) { $userPath = '' }

    $present = $false
    foreach ($entry in $userPath -split ';') {
        if ($entry.Trim().TrimEnd('\') -ieq $Directory.TrimEnd('\')) {
            $present = $true
            break
        }
    }

    if ($present) {
        Write-Output "PATH already contains $Directory."
    } else {
        $updated = if ($userPath.TrimEnd(';')) { "$($userPath.TrimEnd(';'));$Directory" } else { $Directory }
        [Environment]::SetEnvironmentVariable('Path', $updated, 'User')
        Write-Output "Added $Directory to your user PATH."
    }

    # The current session's PATH, so the command works without reopening the
    # terminal. The array subexpression is required rather than decorative: a
    # pipeline that matches one entry or none returns a scalar or $null, and
    # reading .Count off either is an error under Set-StrictMode.
    $sessionPath = if ($env:Path) { $env:Path } else { '' }
    $alreadyThere = @($sessionPath -split ';' |
        Where-Object { $_.Trim().TrimEnd('\') -ieq $Directory.TrimEnd('\') })
    if ($alreadyThere.Count -eq 0) {
        $env:Path = if ($sessionPath.TrimEnd(';')) { "$($sessionPath.TrimEnd(';'));$Directory" } else { $Directory }
    }
}

function Write-ManualPathInstructions {
    param([string] $StateRoot, [string] $BinDir, [string] $Reason)
    Write-Output ''
    Write-Output $Reason
    Write-Output 'Set these for yourself to run the Choreo CLI by name:'
    Write-Output ''
    Write-Output "    `$env:CHOREO_HOME = '$StateRoot'"
    Write-Output "    `$env:Path += ';$BinDir'"
}

# Get-PowerShellProfile reports the profile to set tab completion up in: the
# one this PowerShell reads, unless the tests name another.
function Get-PowerShellProfile {
    if ($env:CHOREO_CLI_POWERSHELL_PROFILE) { return $env:CHOREO_CLI_POWERSHELL_PROFILE }
    return $PROFILE
}

# Write-ManualCompletionInstructions prints the line `completion install` would
# add. It runs the installed binary by its path, never by name: the profile
# evaluates what the command prints, so running it by name would evaluate
# whatever same-named program comes first on PATH at every start.
function Write-ManualCompletionInstructions {
    param([string] $Binary)
    $quoted = "'" + ($Binary -replace '[''\u2018\u2019\u201A\u201B]', '$0$0') + "'"
    Write-Output ''
    Write-Output 'For tab completion, add this line to your PowerShell profile ($PROFILE):'
    Write-Output ''
    Write-Output "    if (Test-Path -LiteralPath $quoted -PathType Leaf) { & $quoted completion powershell | Out-String | Invoke-Expression }"
}

# Add-TabCompletion has the installed shell add tab completion to the profile
# this PowerShell reads. The shell owns that edit, so this script and a user
# running it by hand make the same one.
#
# A failure is a warning: the CLI is installed and on PATH either way. An
# execution policy that refuses unsigned scripts would refuse the profile too,
# and a profile that fails at every start is worse than none, so none is written.
function Add-TabCompletion {
    param([string] $Binary, [string] $CliName)

    Write-Output ''
    $policy = Get-ExecutionPolicy
    if ("$policy" -in @('Restricted', 'AllSigned')) {
        [Console]::Error.WriteLine("warning: PowerShell's execution policy is $policy, so it would not load a profile; tab completion was not set up.")
        Write-ManualCompletionInstructions -Binary $Binary
        return
    }
    & $Binary completion install powershell --profile (Get-PowerShellProfile)
    if ($LASTEXITCODE -ne 0) {
        [Console]::Error.WriteLine("warning: tab completion was not set up. Set it up later with: $CliName completion install")
    }
}

# The skill a coding agent reads to run this CLI is never installed by this
# script: that is choreo skill install, which the user runs. Once they have, an
# upgrade updates it, so the skill stays the version this binary ships. It is
# installed when skills.json, the record of what choreo skill install wrote, is
# in the state root (docs/adr/0031-an-embedded-skill-copied-into-coding-agents.md).
#
# A failure is a warning: the CLI is installed either way. --no-input refuses a
# skill folder changed since it was installed rather than asking about it.
function Update-AgentSkill {
    param([string] $StateRoot, [string] $Binary, [string] $CliName)

    if (-not (Test-Path -LiteralPath (Join-Path $StateRoot 'skills.json'))) {
        Write-Output ''
        Write-Output 'To let your coding agent (Claude Code, Codex, Cursor, ...) use Choreo, run:'
        Write-Output "    $CliName skill install"
        return
    }
    $previousHome = $env:CHOREO_HOME
    $env:CHOREO_HOME = $StateRoot
    try {
        $result = (& $Binary skill update --no-input --output json 2>$null) -join "`n"
        $failed = $LASTEXITCODE -ne 0
    } finally {
        $env:CHOREO_HOME = $previousHome
    }
    if ($failed) {
        [Console]::Error.WriteLine("warning: the choreo-cli skill was not updated. Update it with: $CliName skill update")
        return
    }
    Write-Output ''
    if ($result -match '"status": "(updated|installed)"') {
        Write-Output 'Updated the choreo-cli skill for your coding agents. Restart them to load it.'
    } else {
        Write-Output 'The choreo-cli skill for your coding agents is already this version.'
    }
}

# The earlier Choreo CLI, installed from cli.choreo.dev, lives at the path this
# one installs to, ~\.choreo\bin\choreo.exe, and its replacement is the WSO2
# Developer Platform CLI (wdp). See docs/adr/0030-the-cli-is-rebranded-as-choreo.md.
$WdpInstallCommand = 'iwr https://raw.githubusercontent.com/wso2/wdp-cli/main/scripts/install.ps1 -useb | iex'

# Test-OldChoreoCli reports whether the earlier Choreo CLI is installed in the
# state root. It reads the disk rather than running the binary: only the earlier
# CLI writes .auth and last-update-check.json, and only this one writes cli.
function Test-OldChoreoCli {
    param([string] $Root)
    if (-not (Test-Path -LiteralPath (Join-Path $Root 'bin\choreo.exe') -PathType Leaf)) { return $false }
    if (Test-Path -LiteralPath (Join-Path $Root 'cli')) { return $false }
    return (Test-Path -LiteralPath (Join-Path $Root '.auth')) -or
        (Test-Path -LiteralPath (Join-Path $Root 'last-update-check.json') -PathType Leaf)
}

# Write-WdpExplanation names the earlier Choreo CLI's replacement and how to
# install it. It does not install it: that is the person's choice.
function Write-WdpExplanation {
    Write-Output ''
    Write-Output 'The WSO2 Developer Platform CLI (wdp) replaces the earlier Choreo CLI. To install it:'
    Write-Output ''
    Write-Output "    $WdpInstallCommand"
    Write-Output ''
}

# Remove-OldChoreoCli deletes the earlier Choreo CLI's binary, completion
# script, sign-in and update check. The user PATH entry it added names the same
# bin folder this install uses, so it stays. A link the earlier installer made
# as an administrator is explained rather than removed: removing it needs the
# rights this script does not ask for.
function Remove-OldChoreoCli {
    param([string] $Root)
    foreach ($relative in @('bin\choreo.exe', 'bin\choreo-completion', 'last-update-check.json', '.auth')) {
        $target = Join-Path $Root $relative
        if (Test-Path -LiteralPath $target) {
            Remove-Item -LiteralPath $target -Recurse -Force
        }
    }
    Write-Output "Removed the earlier Choreo CLI from $Root."
    $links = @((Join-Path $Root 'choreo.exe'))
    if ($env:windir) { $links += (Join-Path $env:windir 'choreo.exe') }
    foreach ($link in $links) {
        if (Test-Path -LiteralPath $link) {
            Write-Output "The earlier installer also made $link as an administrator. Remove it from an administrator PowerShell:"
            Write-Output "    Remove-Item -LiteralPath '$link'"
        }
    }
}

# Read-OldChoreoCliAnswer asks whether to remove the earlier Choreo CLI and
# reports the answer, or $null when there is no one to ask.
function Read-OldChoreoCliAnswer {
    if ($env:CHOREO_NO_INPUT -eq '1') { return $null }
    $prompt = 'Remove the earlier Choreo CLI and continue? [y/N]'
    if ($env:CHOREO_CLI_TTY) {
        if (-not (Test-Path -LiteralPath $env:CHOREO_CLI_TTY -PathType Leaf)) { return $null }
        [Console]::Error.Write("$prompt ")
        $line = Get-Content -LiteralPath $env:CHOREO_CLI_TTY -TotalCount 1
        if ($null -eq $line) { return '' }
        return [string] $line
    }
    if (-not [Environment]::UserInteractive -or [Console]::IsInputRedirected) { return $null }
    return Read-Host $prompt
}

# Invoke-OldChoreoCliReplacement runs before anything is downloaded. When the
# earlier Choreo CLI is in the state root, this install would overwrite its
# binary, so a person is asked first. With no one to ask, the install stops and
# deletes nothing, unless CHOREO_REPLACE_OLD_CLI=1 says to go ahead.
function Invoke-OldChoreoCliReplacement {
    param([string] $Root)
    if (-not (Test-OldChoreoCli -Root $Root)) { return }

    Write-Output ''
    Write-Output "An earlier Choreo CLI, installed from cli.choreo.dev, is at $(Join-Path $Root 'bin\choreo.exe')."
    Write-Output 'This Choreo CLI installs to the same path, so the earlier one is removed first:'
    Write-Output 'its binary, completion script, sign-in and update check.'

    if ($env:CHOREO_REPLACE_OLD_CLI -eq '1') {
        Remove-OldChoreoCli -Root $Root
        Write-WdpExplanation
        return
    }
    $answer = Read-OldChoreoCliAnswer
    if ($null -eq $answer) {
        Write-WdpExplanation
        Stop-WithError 'there was no one to ask before removing the earlier Choreo CLI, so nothing was changed. Run again in a terminal, or with CHOREO_REPLACE_OLD_CLI=1 to remove it without asking.'
    }
    if ($answer.Trim() -notin @('y', 'Y', 'yes', 'Yes', 'YES')) {
        Write-WdpExplanation
        Stop-WithError 'the earlier Choreo CLI was left in place, so nothing was installed.'
    }
    Remove-OldChoreoCli -Root $Root
    Write-WdpExplanation
}

function Invoke-Install {
    param([string] $Requested)

    $arch = Resolve-Architecture
    $tag = Resolve-Version -Requested $Requested

    $stateRoot = if ($env:CHOREO_HOME) { $env:CHOREO_HOME } else { Join-Path $HOME '.choreo' }
    $binDir = Join-Path $stateRoot 'bin'
    Invoke-OldChoreoCliReplacement -Root $stateRoot
    $archiveName = "choreo-cli-$tag-windows-$arch.zip"
    $url = "$(Get-ReleaseBaseUrl)/download/$tag/$archiveName"

    Write-Output "Installing the Choreo CLI $tag for windows/$arch."

    # Everything downloaded lands in a directory removed however this script
    # exits, so a failed verification leaves nothing behind to run.
    $tempDir = Join-Path ([System.IO.Path]::GetTempPath()) ("choreo-install-" + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tempDir -Force | Out-Null

    try {
        $archivePath = Join-Path $tempDir $archiveName
        $checksumPath = Join-Path $tempDir 'checksums.txt'

        Write-Output "Downloading $url"
        try {
            Invoke-WebRequest -Uri $url -OutFile $archivePath -UseBasicParsing
        } catch {
            Stop-WithError "could not download $url. Check that $tag is a published release."
        }
        try {
            Invoke-WebRequest -Uri "$(Get-ReleaseBaseUrl)/download/$tag/checksums.txt" `
                -OutFile $checksumPath -UseBasicParsing
        } catch {
            Stop-WithError "could not download the checksum file for $tag, so the archive cannot be verified."
        }

        Assert-Checksum -ArchivePath $archivePath -ChecksumPath $checksumPath -ArchiveName $archiveName

        $unpacked = Join-Path $tempDir 'unpacked'
        Expand-Archive -LiteralPath $archivePath -DestinationPath $unpacked -Force
        # The command's name is chosen when a release is built, so it is read
        # from the archive rather than assumed: the binary is its one .exe.
        $binaries = @(Get-ChildItem -LiteralPath $unpacked -Filter '*.exe' -File)
        if ($binaries.Count -ne 1) {
            Stop-WithError "the archive did not contain exactly one binary; found $($binaries.Count)."
        }
        $extracted = $binaries[0].FullName
        $cliName = $binaries[0].BaseName

        New-Item -ItemType Directory -Path $binDir -Force | Out-Null
        # Replacing the binary through a staged copy beside its final path keeps a
        # failed move from leaving a half-written executable where the finished one
        # belongs. The staging name carries this process id so two runs at once
        # cannot stage onto each other.
        $staged = Join-Path $binDir (".choreo.install.$PID.exe")
        Move-Item -LiteralPath $extracted -Destination $staged -Force
        $installed = Join-Path $binDir "$cliName.exe"
        try {
            Move-Item -LiteralPath $staged -Destination $installed -Force
        } catch {
            Remove-Item -LiteralPath $staged -Force -ErrorAction SilentlyContinue
            Stop-WithError "could not replace ${installed}: $($_.Exception.Message). Close any running $cliName and try again."
        }
        Write-Output "Installed $installed"

        # An earlier install under another name would otherwise stay on PATH and
        # never be updated again. The name installed is recorded so the
        # uninstaller knows what to remove; an install without the record is
        # taken to be choreo.
        $nameRecord = Join-Path $binDir '.cli-name'
        $previousName = 'choreo'
        if (Test-Path -LiteralPath $nameRecord) {
            $recorded = (Get-Content -LiteralPath $nameRecord -TotalCount 1)
            if ($recorded -and $recorded -notmatch '[\\/]' -and $recorded -notin @('.', '..')) {
                $previousName = $recorded.Trim()
            }
        }
        $previous = Join-Path $binDir "$previousName.exe"
        if ($previousName -ne $cliName -and (Test-Path -LiteralPath $previous)) {
            Remove-Item -LiteralPath $previous -Force -ErrorAction SilentlyContinue
            Write-Output "Removed ${previous}: the command is now $cliName."
        }
        Set-Content -LiteralPath $nameRecord -Value $cliName -Encoding ascii

        if ($env:CHOREO_CLI_NO_PROFILE) {
            Write-ManualPathInstructions -StateRoot $stateRoot -BinDir $binDir `
                -Reason 'Left your environment untouched, as asked.'
            Write-ManualCompletionInstructions -Binary $installed
        } else {
            # The state root is recorded, not just used: an installation under a
            # non-default CHOREO_HOME would otherwise leave the installed shell reading
            # its state from the default root.
            [Environment]::SetEnvironmentVariable('CHOREO_HOME', $stateRoot, 'User')
            $env:CHOREO_HOME = $stateRoot
            Add-ToUserPath -Directory $binDir
            Add-TabCompletion -Binary $installed -CliName $cliName
        }

        Update-AgentSkill -StateRoot $stateRoot -Binary $installed -CliName $cliName

        Write-Output ''
        Write-Output "The Choreo CLI $tag is installed. Run: $cliName --help"
    } finally {
        Remove-Item -LiteralPath $tempDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}

Invoke-Install -Requested $Version
