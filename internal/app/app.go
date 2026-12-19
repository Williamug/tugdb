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

// Version is set at build time with -ldflags "-X .../internal/app.Version=...".
var Version = "dev"
