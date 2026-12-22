//go:build !unix

package config

import "os"

// foreignOwner is false where files have no Unix owner.
func foreignOwner(os.FileInfo) bool { return false }
