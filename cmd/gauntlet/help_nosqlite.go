// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !sqlite

package main

// haveSQLite reports whether this build linked the sqlite driver (see
// help_sqlite.go for the sqlite build). crushNote in help.go words the
// crush line from it.
const haveSQLite = false
