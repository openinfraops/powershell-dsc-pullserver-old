package global

import "github.com/openinfraops/powershell-dsc-pullserver/internal/config"

// Global application config (set at startup)
var AppConfig *config.AppConfig

// SecretCertFile returns the path of the public encryption certificate used to
// encrypt secrets (empty if the config is not loaded).
func SecretCertFile() string {
	if AppConfig == nil {
		return ""
	}
	return AppConfig.DSCPullServer.SecretCertificateFile
}

// SecretCertThumbprint returns the thumbprint of the secret encryption
// certificate (empty if the config is not loaded).
func SecretCertThumbprint() string {
	if AppConfig == nil {
		return ""
	}
	return AppConfig.DSCPullServer.SecretCertificateThumbprint
}
