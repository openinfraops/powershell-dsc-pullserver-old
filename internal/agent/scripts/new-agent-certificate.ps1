# new-agent-certificate.ps1 - create the agent certificate (brief section 5).
# Invoked by dsc-agent. Creates a self-signed RSA certificate in LocalMachine\My
# with a non-exportable legacy-CSP key, the Document Encryption EKU and the
# Client Authentication EKU, subject CN=<computername> dsc-agent, friendly name
# "DSC Agent". Prints the thumbprint and expiry as JSON on stdout.
# VERIFY(S1): (a) -KeyExportPolicy NonExportable is honoured with the legacy CSP
# type; (b) the extra Client Auth EKU can be added via -TextExtension; (c) the
# LCM can decrypt a credential with this certificate.
param()
$ErrorActionPreference = 'Stop'

$cert = New-SelfSignedCertificate `
    -Type DocumentEncryptionCertLegacyCsp `
    -KeyExportPolicy NonExportable `
    -CertStoreLocation Cert:\LocalMachine\My `
    -HashAlgorithm SHA256 `
    -Subject ("CN=" + $env:COMPUTERNAME + " dsc-agent") `
    -FriendlyName 'DSC Agent' `
    -TextExtension @("2.5.29.37={text}1.3.6.1.5.5.7.3.2")

[pscustomobject]@{
    Thumbprint = $cert.Thumbprint
    NotAfter   = $cert.NotAfter.ToString('o')
} | ConvertTo-Json -Compress
