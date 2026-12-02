//go:build !windows

/* SPDX-License-Identifier: MIT
 *
 * Mogo: environment switches for server-side on-demand slot peers.
 */

package main

import (
	"fmt"
	"os"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/device"
)

const (
	// ENV_AWG_SLOT_TABLE is the path of the slot table; unset keeps upstream behavior.
	ENV_AWG_SLOT_TABLE = "AWG_SLOT_TABLE"
	// ENV_AWG_SLOT_IDLE is the idle duration (Go duration, e.g. "10m") after which a slot peer is removed.
	ENV_AWG_SLOT_IDLE = "AWG_SLOT_IDLE"
)

// loadSlotTableFromEnv returns a nil table when AWG_SLOT_TABLE is unset.
func loadSlotTableFromEnv() (*device.SlotTable, time.Duration, error) {
	path := os.Getenv(ENV_AWG_SLOT_TABLE)
	if path == "" {
		return nil, 0, nil
	}
	idle := device.DefaultSlotIdle
	if s := os.Getenv(ENV_AWG_SLOT_IDLE); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, 0, fmt.Errorf("invalid %s %q: %w", ENV_AWG_SLOT_IDLE, s, err)
		}
		idle = d
	}
	if idle <= device.RejectAfterTime {
		return nil, 0, fmt.Errorf("%s %v must be larger than reject_after_time %v", ENV_AWG_SLOT_IDLE, idle, device.RejectAfterTime)
	}
	table, err := device.LoadSlotTable(path)
	if err != nil {
		return nil, 0, err
	}
	return table, idle, nil
}
