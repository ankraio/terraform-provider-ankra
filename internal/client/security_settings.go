// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
)

const securitySettingsPath = "/api/v1/org/security/settings"

const (
	// SecuritySettingsDefaultCriticalFixDays is the platform's deadline for
	// fixing a critical issue, for an organisation that set none.
	SecuritySettingsDefaultCriticalFixDays = 30
	// SecuritySettingsDefaultHighFixDays is the platform's deadline for
	// fixing a high issue, for an organisation that set none.
	SecuritySettingsDefaultHighFixDays = 90
)

// SecuritySettings is the organisation's fix deadlines in force, the goals
// the Security dashboard measures against. IsDefault is true while the
// organisation never set them (both are the platform's); UpdatedAt is nil
// then.
type SecuritySettings struct {
	CriticalFixDays int64   `json:"critical_fix_days"`
	HighFixDays     int64   `json:"high_fix_days"`
	IsDefault       bool    `json:"is_default"`
	UpdatedAt       *string `json:"updated_at"`
}

// SecuritySettingsUpdate is the settings write. The platform requires both
// deadlines, each 1 to 365 days.
type SecuritySettingsUpdate struct {
	CriticalFixDays int64 `json:"critical_fix_days"`
	HighFixDays     int64 `json:"high_fix_days"`
}

// GetSecuritySettings returns the organisation's fix deadlines; an
// organisation that never set them reads the platform defaults.
func (client *Client) GetSecuritySettings(ctx context.Context) (*SecuritySettings, error) {
	var settings SecuritySettings
	if err := client.doRequest(ctx, http.MethodGet, securitySettingsPath, nil, &settings); err != nil {
		return nil, err
	}
	return &settings, nil
}

// UpdateSecuritySettings replaces the organisation's fix deadlines. The
// platform has no reset: once written, the deadlines are the organisation's
// own (IsDefault false), even when they equal the defaults.
func (client *Client) UpdateSecuritySettings(ctx context.Context, request SecuritySettingsUpdate) (*SecuritySettings, error) {
	var settings SecuritySettings
	if err := client.doRequest(ctx, http.MethodPut, securitySettingsPath, request, &settings); err != nil {
		return nil, err
	}
	return &settings, nil
}
