package config

import "strings"

// Overrides is the configured values with a few command-line answers on top. Only the knobs a
// person changes per invocation are overridable; everything else belongs in .env, where it is
// recorded rather than retyped.
//
// A nil pointer is no answer; so is a blank string, which is how a shell wrapper passes an option
// it did not receive. Neither changes what .env said.
//
// Java: OverridableConfig, which wrapped a BootstrapConfig and answered each accessor from the
// override or the base. Here Apply writes the answers into a copy of the base, which reads the
// same from every accessor and every derived address.
type Overrides struct {
	// WrapperDir is --wrapper-dir. Taken as given, not stripped (the Java override did not strip
	// it either); WrapperDir's own resolution trims it.
	WrapperDir *string
	SkipBuild  *bool
	// ShipMains is --ship-mains; unset is no answer, so .env keeps it.
	ShipMains *bool
	Tui       *bool
	// PlatformEnv is --platform-env; blank is no answer, so .env keeps it.
	PlatformEnv string
	// Domain is --domain; blank is no answer, so .env keeps it.
	Domain string
	// PublicIP is --public-ip; blank is no answer, so .env keeps it.
	PublicIP string
	// AcmeMode is --acme-mode; blank is no answer, so .env keeps it.
	AcmeMode string
	// AcmeEmail is --acme-email; blank is no answer, so .env keeps it.
	AcmeEmail string
	// AcmeExtraSans is --acme-extra-san, repeatable: the option's values joined with commas,
	// which is the one spelling ExtraSans parses. Blank is no answer, so .env keeps it.
	AcmeExtraSans string
	// AndroidSigningKey is --android-signing-key; blank is no answer, so .env keeps it.
	AndroidSigningKey string
	// AndroidSigningKeyPasswordFile is --android-signing-key-password-file; blank is no answer.
	AndroidSigningKeyPasswordFile string
	// AndroidSigningKeyOut is --android-signing-key-out; blank is no answer.
	AndroidSigningKeyOut string
}

// Apply answers base with the overrides that were given. Everything not answered on the command
// line still comes from the file.
//
// KeepBuilder is not overridable on purpose: it is standing configuration of the MACHINE — a dev
// loop keeps the warm cache, a server does not — rather than an answer one run gives.
func (o Overrides) Apply(base BootstrapConfig) BootstrapConfig {
	c := base
	if o.WrapperDir != nil {
		c.WrapperDir = *o.WrapperDir
	}
	if o.SkipBuild != nil {
		c.SkipBuild = *o.SkipBuild
	}
	if o.ShipMains != nil {
		c.ShipMains = *o.ShipMains
	}
	if o.Tui != nil {
		c.Tui = *o.Tui
	}
	answer(&c.EnvName, o.PlatformEnv)
	answer(&c.Domain, o.Domain)
	answer(&c.PublicIP, o.PublicIP)
	answer(&c.AcmeMode, o.AcmeMode)
	answer(&c.AcmeEmail, o.AcmeEmail)
	answer(&c.AcmeExtraSans, o.AcmeExtraSans)
	answer(&c.AndroidSigningKey, o.AndroidSigningKey)
	answer(&c.AndroidSigningKeyPasswordFile, o.AndroidSigningKeyPasswordFile)
	answer(&c.AndroidSigningKeyOut, o.AndroidSigningKeyOut)
	return c
}

func answer(field *string, value string) {
	if v := strings.TrimSpace(value); v != "" {
		*field = v
	}
}
