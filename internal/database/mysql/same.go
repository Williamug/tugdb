package mysql

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// SameDatabase reports whether two connections lead to the same database on
// the same server, whatever names and addresses they use. Replacing tables
// there would destroy the source.
//
// It takes a named lock through one connection and looks for it through the
// other: that needs no privilege, writes nothing, and works on every version.
func SameDatabase(ctx context.Context, a, b *Conn) (bool, error) {
	same, err := sameServer(ctx, a, b)
	if err != nil || !same {
		return false, err
	}
	if a.Database == b.Database {
		return true, nil
	}
	// Database names differing only in case are the same one on servers that
	// store or compare them in lower case.
	var lower int
	if err := b.DB.QueryRowContext(ctx, "SELECT @@lower_case_table_names").Scan(&lower); err != nil {
		return false, err
	}
	return lower != 0 && strings.EqualFold(a.Database, b.Database), nil
}

func sameServer(ctx context.Context, a, b *Conn) (bool, error) {
	id := make([]byte, 12)
	rand.Read(id)
	name := "tugdb-" + hex.EncodeToString(id)

	// The lock belongs to a session, so keep one.
	c, err := a.DB.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer c.Close()
	var got *int
	if err := c.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", name).Scan(&got); err != nil || got == nil || *got != 1 {
		// Some clusters refuse named locks (Percona XtraDB Cluster).
		return sameIdentity(ctx, a, b)
	}
	defer c.ExecContext(context.WithoutCancel(ctx), "DO RELEASE_LOCK(?)", name)
	var held bool
	if err := b.DB.QueryRowContext(ctx, "SELECT IS_USED_LOCK(?) IS NOT NULL", name).Scan(&held); err != nil {
		return false, err
	}
	return held, nil
}

// sameIdentity compares what each server says about itself.
func sameIdentity(ctx context.Context, a, b *Conn) (bool, error) {
	var ids [2]string
	for i, c := range []*Conn{a, b} {
		if err := c.DB.QueryRowContext(ctx, "SELECT CONCAT_WS('|', @@hostname, @@port, @@datadir, @@version)").Scan(&ids[i]); err != nil {
			return false, fmt.Errorf("identify the server: %w", err)
		}
	}
	return ids[0] == ids[1], nil
}
