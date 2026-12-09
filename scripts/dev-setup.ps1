<#
.SYNOPSIS
    Windows version of scripts/dev-setup.sh: prepares the local files that docker-compose.yml
    needs, without overwriting any of them.

.DESCRIPTION
    Writes the same files as scripts/dev-setup.sh, in the same formats, so a checkout set up on
    Windows works with the same docker-compose.yml. Every file written here is git-ignored.
    Values of secrets are never printed. Run it again at any time: it only creates what is
    missing (the broker definitions are rebuilt at each run, like the sh script does, and a
    stale API URL in WebFrontEnd/.env is replaced).

    Needs only Windows PowerShell 5.1 (built into Windows 10/11) or PowerShell 7: no openssl,
    no jq. Files are written in UTF-8 without BOM, with LF line endings, since they are read
    by Linux containers.

    Keep it in step with scripts/dev-setup.sh.

.EXAMPLE
    scripts\dev-setup.cmd

.EXAMPLE
    powershell -NoProfile -ExecutionPolicy Bypass -File scripts\dev-setup.ps1
#>
#Requires -Version 5.1
[CmdletBinding()]
param()

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

# All paths are absolute: .NET file calls do not follow the PowerShell location.
$Root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
$Rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()

function Get-RepoPath([string]$Relative) {
    Join-Path $Root $Relative
}

function Write-Step([string]$Message) {
    Write-Host $Message
}

# --- Random values (same sizes as the openssl calls of the sh scripts) -----------------------

function Get-RandomBytes([int]$Count) {
    $bytes = New-Object byte[] $Count
    $Rng.GetBytes($bytes)
    , $bytes
}

function Get-RandomHex([int]$Count) {
    # openssl rand -hex <Count>
    [BitConverter]::ToString((Get-RandomBytes $Count)).Replace('-', '').ToLowerInvariant()
}

function Get-RandomBase64([int]$Count) {
    # openssl rand -base64 <Count>
    [Convert]::ToBase64String((Get-RandomBytes $Count))
}

# --- Text files: UTF-8 without BOM, LF line endings -----------------------------------------

function Write-TextFile([string]$Path, [string[]]$Lines) {
    # Written next to the target, then moved: an interrupted run leaves no half file.
    $tmp = "$Path.tmp.$PID"
    try {
        [IO.File]::WriteAllText($tmp, (($Lines -join "`n") + "`n"), $Utf8NoBom)
        Move-Item -LiteralPath $tmp -Destination $Path -Force
    } finally {
        if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force }
    }
}

function Add-TextLine([string]$Path, [string]$Line) {
    $text = "$Line`n"
    $bytes = [IO.File]::ReadAllBytes($Path)
    if ($bytes.Length -gt 0 -and $bytes[$bytes.Length - 1] -ne 10) {
        $text = "`n$text" # the file was edited by hand and has no final newline
    }
    [IO.File]::AppendAllText($Path, $text, $Utf8NoBom)
}

function Get-EnvValue([string]$Path, [string]$Name) {
    # Last assignment wins, like `sed -n 's/^NAME=//p' | tail -n 1`. $null when unset.
    $value = $null
    foreach ($line in [IO.File]::ReadAllLines($Path)) {
        if ($line.StartsWith("$Name=")) { $value = $line.Substring($Name.Length + 1) }
    }
    $value
}

# --- DER / PEM encoding of the RSA key pair (the formats of `openssl genpkey` and `pkey -pubout`)
# Windows PowerShell 5.1 runs on .NET Framework, which cannot export keys as PEM: encode them here.

function New-Der([byte]$Tag, [byte[]]$Content) {
    $stream = New-Object IO.MemoryStream
    $stream.WriteByte($Tag)
    $length = $Content.Length
    if ($length -lt 0x80) {
        $stream.WriteByte([byte]$length)
    } else {
        $lengthBytes = New-Object System.Collections.Generic.List[byte]
        while ($length -gt 0) {
            $lengthBytes.Insert(0, [byte]($length -band 0xff))
            $length = $length -shr 8
        }
        $stream.WriteByte([byte](0x80 -bor $lengthBytes.Count))
        $stream.Write($lengthBytes.ToArray(), 0, $lengthBytes.Count)
    }
    $stream.Write($Content, 0, $Content.Length)
    , $stream.ToArray()
}

function Join-Bytes([object[]]$Parts) {
    $stream = New-Object IO.MemoryStream
    foreach ($part in $Parts) { $stream.Write([byte[]]$part, 0, $part.Length) }
    , $stream.ToArray()
}

function New-DerInteger([byte[]]$Unsigned) {
    # Big-endian unsigned value: drop the leading zeros, then add one if the high bit is set.
    $start = 0
    while ($start -lt $Unsigned.Length - 1 -and $Unsigned[$start] -eq 0) { $start++ }
    [byte[]]$value = $Unsigned[$start..($Unsigned.Length - 1)]
    if ($value[0] -band 0x80) { $value = Join-Bytes @([byte[]]@(0), $value) }
    New-Der 0x02 $value
}

function ConvertTo-Pem([string]$Label, [byte[]]$Der) {
    $base64 = [Convert]::ToBase64String($Der)
    $lines = New-Object System.Collections.Generic.List[string]
    $lines.Add("-----BEGIN $Label-----")
    for ($i = 0; $i -lt $base64.Length; $i += 64) {
        $lines.Add($base64.Substring($i, [Math]::Min(64, $base64.Length - $i)))
    }
    $lines.Add("-----END $Label-----")
    , $lines.ToArray()
}

function New-RsaKey([int]$Bits) {
    if ([System.Security.Cryptography.RSA].GetMethod('Create', [type[]]@([int]))) {
        return [System.Security.Cryptography.RSA]::Create($Bits) # .NET Framework 4.7.2+, PowerShell 7
    }
    New-Object System.Security.Cryptography.RSACryptoServiceProvider($Bits)
}

function New-RsaKeyPairPem([int]$Bits) {
    $rsa = New-RsaKey $Bits
    try {
        ConvertTo-RsaPem $rsa
    } finally {
        $rsa.Dispose()
    }
}

function ConvertTo-RsaPem([System.Security.Cryptography.RSA]$Rsa) {
    $k = $Rsa.ExportParameters($true)
    # AlgorithmIdentifier { rsaEncryption (1.2.840.113549.1.1.1), NULL }
    [byte[]]$rsaAlgorithm = 0x30, 0x0d, 0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x01, 0x01, 0x05, 0x00
    $zero = New-DerInteger ([byte[]]@(0))
    # PKCS#1 RSAPrivateKey, wrapped in a PKCS#8 PrivateKeyInfo ("BEGIN PRIVATE KEY").
    $pkcs1 = New-Der 0x30 (Join-Bytes @(
            $zero,
            (New-DerInteger $k.Modulus), (New-DerInteger $k.Exponent), (New-DerInteger $k.D),
            (New-DerInteger $k.P), (New-DerInteger $k.Q),
            (New-DerInteger $k.DP), (New-DerInteger $k.DQ), (New-DerInteger $k.InverseQ)))
    $pkcs8 = New-Der 0x30 (Join-Bytes @($zero, $rsaAlgorithm, (New-Der 0x04 $pkcs1)))
    # PKCS#1 RSAPublicKey, wrapped in a SubjectPublicKeyInfo ("BEGIN PUBLIC KEY").
    $rsaPublic = New-Der 0x30 (Join-Bytes @((New-DerInteger $k.Modulus), (New-DerInteger $k.Exponent)))
    $spki = New-Der 0x30 (Join-Bytes @($rsaAlgorithm, (New-Der 0x03 (Join-Bytes @([byte[]]@(0), $rsaPublic)))))
    @{
        Private = ConvertTo-Pem 'PRIVATE KEY' $pkcs8
        Public  = ConvertTo-Pem 'PUBLIC KEY' $spki
    }
}

# --- Checks that the sh script does not need --------------------------------------------------

function Test-LfCheckout {
    # These files are read inside Linux containers: with CRLF, minio-init fails at its first line.
    $mounted = @('file-service/deploy/minio/init.sh', 'deploy/rabbitmq/10-definitions.conf')
    $crlf = @($mounted | Where-Object {
            $path = Get-RepoPath $_
            (Test-Path -LiteralPath $path) -and ([IO.File]::ReadAllText($path).Contains("`r"))
        })
    if ($crlf.Count -gt 0) {
        Write-Warning ("These files have Windows (CRLF) line endings: $($crlf -join ', '). " +
            'The containers that read them will fail. See "Windows" in README.md to check them ' +
            'out again with LF endings.')
    }
}

function Test-Docker {
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
        Write-Warning 'docker was not found in PATH: install Docker Desktop (WSL 2 backend) before `docker compose up`.'
    }
}

# --- Steps -------------------------------------------------------------------------------------

function Initialize-RootEnv {
    # 1. Root .env: File Service secrets (random) + the settings of .env.example.
    #    Same content as file-service/deploy/minio/gen-dev-env.sh followed by .env.example.
    $envFile = Get-RepoPath '.env'
    if (Test-Path -LiteralPath $envFile) {
        Write-Step '.env already exists, keeping it'
        # Older files have no download-token secret: add it, touch nothing else.
        if ($null -eq (Get-EnvValue $envFile 'FS_DOWNLOAD_TOKEN_SECRET')) {
            Add-TextLine $envFile "FS_DOWNLOAD_TOKEN_SECRET=$(Get-RandomHex 32)"
            Write-Step '.env: added FS_DOWNLOAD_TOKEN_SECRET (value not shown)'
        }
        # Settings added to .env.example since .env was written: appended with their default
        # value, so Initialize-FrontendEnv and check-dev-setup.py see them (compose has the
        # same defaults).
        foreach ($line in [IO.File]::ReadAllLines((Get-RepoPath '.env.example'))) {
            if ($line -notmatch '^([A-Za-z_][A-Za-z0-9_]*)=') { continue }
            $name = $Matches[1]
            if ($null -eq (Get-EnvValue $envFile $name)) {
                Add-TextLine $envFile $line
                Write-Step ".env: added $name from .env.example"
            }
        }
        return
    }
    $lines = @(
        '# Local dev secrets of the File Service, generated by deploy/minio/gen-dev-env.sh.'
        '# Git-ignored: never commit, copy or print this file.'
        "MINIO_ROOT_USER=admin-$(Get-RandomHex 6)"
        "MINIO_ROOT_PASSWORD=$(Get-RandomHex 24)"
        "MINIO_KMS_SECRET_KEY=brightfield-dev-key:$(Get-RandomBase64 32)"
        'FS_MINIO_ACCESS_KEY=file-service'
        "FS_MINIO_SECRET_KEY=$(Get-RandomHex 24)"
        "FS_DOWNLOAD_TOKEN_SECRET=$(Get-RandomHex 32)"
        ''
    ) + [IO.File]::ReadAllLines((Get-RepoPath '.env.example'))
    Write-TextFile $envFile $lines
    Write-Step 'wrote .env (File Service secrets not shown)'
}

function Initialize-BrokerDefinitions {
    # 2. Broker users: the definitions of message-broker/ only hold password hashes, so every
    #    machine gets its own random passwords (BROKER_PASSWORD_<USER> in .env) and a local copy
    #    of the definitions with their hashes. Topology, users and permissions stay those of
    #    message-broker/. Rebuilt at each run, so a change in message-broker/ is picked up.
    $envFile = Get-RepoPath '.env'
    $name = Get-EnvValue $envFile 'BRIGHTFIELD_BROKER_DEFINITIONS'
    if ([string]::IsNullOrEmpty($name)) { $name = 'definitions.json' }
    $source = "message-broker/$name"
    if (-not (Test-Path -LiteralPath (Get-RepoPath $source) -PathType Leaf)) {
        throw "$source not found: check BRIGHTFIELD_BROKER_DEFINITIONS in .env"
    }
    $original = [IO.File]::ReadAllText((Get-RepoPath $source)) | ConvertFrom-Json
    $definitions = [IO.File]::ReadAllText((Get-RepoPath $source)) | ConvertFrom-Json

    $sha256 = [System.Security.Cryptography.SHA256]::Create()
    $hashes = @{}
    try {
        foreach ($user in @($definitions.users)) {
            $var = 'BROKER_PASSWORD_' + ($user.name.ToUpperInvariant() -replace '-', '_')
            $password = Get-EnvValue $envFile $var
            if ($null -eq $password) {
                $password = Get-RandomHex 16
                Add-TextLine $envFile "$var=$password"
            }
            # RabbitMQ rabbit_password_hashing_sha256: base64(salt + sha256(salt + password)), 4-byte salt.
            $salt = Get-RandomBytes 4
            $digest = $sha256.ComputeHash((Join-Bytes @($salt, [Text.Encoding]::UTF8.GetBytes($password))))
            $user.password_hash = [Convert]::ToBase64String((Join-Bytes @($salt, $digest)))
            $hashes[$user.name] = $user.password_hash
        }
    } finally {
        $sha256.Dispose()
    }

    if ($PSVersionTable.PSVersion.Major -lt 6) {
        # Windows PowerShell 5.1 would write some arrays as {"value": [...], "Count": n}.
        Remove-TypeData -TypeName System.Array -ErrorAction SilentlyContinue
    }
    $json = ($definitions | ConvertTo-Json -Depth 100) -replace "`r`n", "`n"

    # Never hand RabbitMQ a file that lost something on the way: same arrays, same users, new hashes.
    $written = $json | ConvertFrom-Json
    foreach ($property in $original.PSObject.Properties) {
        $before = $property.Value
        $after = $written.PSObject.Properties[$property.Name]
        if ($null -eq $after -or (($before -is [array]) -and -not ($after.Value -is [array] -and
                    @($after.Value).Count -eq @($before).Count))) {
            throw "could not rewrite $source (section '$($property.Name)' changed); use scripts/dev-setup.sh from WSL or Git Bash"
        }
    }
    foreach ($user in @($written.users)) {
        if ($user.password_hash -ne $hashes[$user.name] -or -not ($user.tags -is [array])) {
            throw "could not rewrite $source (user '$($user.name)'); use scripts/dev-setup.sh from WSL or Git Bash"
        }
    }

    Write-TextFile (Get-RepoPath 'deploy/rabbitmq/definitions.local.json') @($json)
    Write-Step "wrote deploy/rabbitmq/definitions.local.json from $source (broker passwords in .env, not shown)"
}

function Initialize-JwtKeys {
    # 3. JWT key pair of the auth service: private key for auth-company only, public key for the others.
    $private = Get-RepoPath 'auth-service/keys/jwt_private.pem'
    if (Test-Path -LiteralPath $private) {
        Write-Step 'auth-service/keys/ already has a key pair, keeping it'
        return
    }
    New-Item -ItemType Directory -Force -Path (Get-RepoPath 'auth-service/keys') | Out-Null
    $pair = New-RsaKeyPairPem 2048
    Write-TextFile $private $pair.Private
    Write-TextFile (Get-RepoPath 'auth-service/keys/jwt_public.pem') $pair.Public
    Write-Step 'wrote auth-service/keys/jwt_private.pem and jwt_public.pem'
}

function Copy-ServiceEnv([string]$Example, [string]$Target) {
    if (Test-Path -LiteralPath (Get-RepoPath $Target)) {
        Write-Step "$Target already exists, keeping it"
        return
    }
    Copy-Item -LiteralPath (Get-RepoPath $Example) -Destination (Get-RepoPath $Target)
    Write-Step "wrote $Target"
}

function Initialize-ServiceEnvs {
    # 4. Env files of the services that have a compose snippet. Their broker password is set by
    #    docker-compose.yml from .env (BROKER_PASSWORD_CAMPAIGN_MANAGER, _GENERATION_WORKER).
    Copy-ServiceEnv 'CampaignManager/.env.example' 'CampaignManager/.env.campaign-manager'
    Copy-ServiceEnv 'campaign-generation-worker/.env.example' 'campaign-generation-worker/.env.generation-worker'
}

function Initialize-FrontendEnv {
    # 5. Frontend: the API base URL is read when the image is built.
    #    Same origin as the web app: https://localhost, with the port only when it is not 443.
    $target = Get-RepoPath 'WebFrontEnd/.env'
    $port = Get-EnvValue (Get-RepoPath '.env') 'BRIGHTFIELD_HTTPS_PORT'
    $url = 'https://localhost'
    if (-not [string]::IsNullOrEmpty($port) -and $port -ne '443') { $url = "https://localhost:$port" }
    if (-not (Test-Path -LiteralPath $target)) {
        Write-TextFile $target @("VITE_API_BASE_URL=$url")
        Write-Step 'wrote WebFrontEnd/.env'
        return
    }
    # An empty value (same origin) works too. Any other value is left over from an older setup
    # (http://localhost:8080 before HTTPS, or another port): the built app would fail on every
    # call, so it is replaced. The file holds no secret; its other lines are kept.
    $current = Get-EnvValue $target 'VITE_API_BASE_URL'
    if ([string]::IsNullOrEmpty($current) -or $current -ceq $url) {
        Write-Step 'WebFrontEnd/.env already exists, keeping it'
        return
    }
    $lines = @([IO.File]::ReadAllLines($target) | Where-Object { -not $_.StartsWith('VITE_API_BASE_URL=') })
    Write-TextFile $target ($lines + "VITE_API_BASE_URL=$url")
    Write-Step "WebFrontEnd/.env: VITE_API_BASE_URL was $current, now $url (rebuild web-frontend)"
}

function Initialize-GatewayCertificate {
    # 6. HTTPS certificate of the gateway, like api-gateway/scripts/gen-dev-cert.sh: self-signed
    #    for localhost and 127.0.0.1, valid 30 days. A new one only when it is missing or expires
    #    within a day. Needs .NET Framework 4.7.2+ (Windows 10 1803+) or PowerShell 7.
    $dir = Get-RepoPath 'api-gateway/certs'
    $crt = Join-Path $dir 'tls.crt'
    $key = Join-Path $dir 'tls.key'
    if ((Test-Path -LiteralPath $crt) -and (Test-Path -LiteralPath $key)) {
        $existing = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2(, [IO.File]::ReadAllBytes($crt))
        if ($existing.NotAfter -gt (Get-Date).AddDays(1)) {
            Write-Step 'api-gateway/certs/ already has a valid certificate, keeping it'
            return
        }
    }
    $x509 = 'System.Security.Cryptography.X509Certificates'
    $rsa = New-RsaKey 2048
    try {
        $request = New-Object "$x509.CertificateRequest"('CN=localhost', $rsa,
            [System.Security.Cryptography.HashAlgorithmName]::SHA256,
            [System.Security.Cryptography.RSASignaturePadding]::Pkcs1)
        $names = New-Object "$x509.SubjectAlternativeNameBuilder"
        $names.AddDnsName('localhost')
        $names.AddIpAddress([System.Net.IPAddress]::Loopback)
        $request.CertificateExtensions.Add($names.Build())
        # The same extensions as the sh script: the tests and curl trust this certificate as its
        # own CA, and Python 3.13+ refuses a CA certificate without keyUsage.
        $request.CertificateExtensions.Add((New-Object "$x509.X509BasicConstraintsExtension"($true, $false, 0, $true)))
        $usage = [System.Security.Cryptography.X509Certificates.X509KeyUsageFlags]'DigitalSignature, KeyEncipherment, KeyCertSign'
        $request.CertificateExtensions.Add((New-Object "$x509.X509KeyUsageExtension"($usage, $true)))
        $serverAuth = New-Object System.Security.Cryptography.OidCollection
        [void]$serverAuth.Add((New-Object System.Security.Cryptography.Oid('1.3.6.1.5.5.7.3.1')))
        $request.CertificateExtensions.Add((New-Object "$x509.X509EnhancedKeyUsageExtension"($serverAuth, $false)))
        $request.CertificateExtensions.Add((New-Object "$x509.X509SubjectKeyIdentifierExtension"($request.PublicKey, $false)))
        $now = [DateTimeOffset]::UtcNow
        $certificate = $request.CreateSelfSigned($now.AddMinutes(-5), $now.AddDays(30))
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        Write-TextFile $key (ConvertTo-RsaPem $rsa).Private
        Write-TextFile $crt (ConvertTo-Pem 'CERTIFICATE' $certificate.RawData)
    } finally {
        $rsa.Dispose()
    }
    Write-Step 'wrote api-gateway/certs/tls.crt and tls.key'
}

try {
    Test-LfCheckout
    Initialize-RootEnv
    Initialize-BrokerDefinitions
    Initialize-JwtKeys
    Initialize-ServiceEnvs
    Initialize-FrontendEnv
    Initialize-GatewayCertificate
    Test-Docker
    Write-Host ''
    Write-Host 'Then: docker compose up -d --build, and open https://localhost' -ForegroundColor Green
} catch {
    Write-Host "dev-setup failed: $($_.Exception.Message)" -ForegroundColor Red
    exit 1
} finally {
    $Rng.Dispose()
}
