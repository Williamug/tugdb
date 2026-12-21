// Package app holds product-wide identity values.
package app

// Product is the display name.
const Product = "TugDB"

// Binary is the command users type.
const Binary = "tug"

// Name is the config folder name and keyring service name.
const Name = "tugdb"

// EnvPrefix prefixes every environment variable the tool reads.
const EnvPrefix = "TUGDB"

// Version and Commit are set at build time with
// -ldflags "-X .../internal/app.Version=... -X .../internal/app.Commit=...".
var (
	Version = "dev"
	Commit  = ""
)

// VersionLine is what `tug version` prints, e.g. "TugDB v1.0.0 (commit 1a2b3c4)".
// The runner on a server must print the same line as the tug that deployed it.
func VersionLine() string {
	if Commit == "" {
		return Product + " " + Version
	}
	return Product + " " + Version + " (commit " + Commit + ")"
}
