// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

// BastionAllowlistLanes are the cluster kinds whose bastion enforces a
// per-cluster SSH source allowlist.
var BastionAllowlistLanes = []string{LaneHetzner, LaneOVH, LaneUpCloud, LaneDigitalOcean}

// BastionAllowedIPs is a cluster's bastion SSH source policy: the allowlist
// and whether SSH is restricted. Configured tells a list that was cleared
// (true, empty) from one never set (false, empty). BastionSSHRestricted is
// nil on a platform that does not report it; there a list with entries
// restricts and an empty one leaves SSH open to every source.
type BastionAllowedIPs struct {
	NodeID               string   `json:"node_id"`
	Kind                 string   `json:"kind"`
	Name                 string   `json:"name"`
	BastionAllowedIPs    []string `json:"bastion_allowed_ips"`
	BastionSSHRestricted *bool    `json:"bastion_ssh_restricted"`
	Configured           bool     `json:"configured"`
}

type bastionAllowedIPsUpdate struct {
	BastionAllowedIPs    []string `json:"bastion_allowed_ips"`
	BastionSSHRestricted *bool    `json:"bastion_ssh_restricted,omitempty"`
}

func bastionAllowedIPsPath(lane, clusterID string) string {
	return "/api/v1/clusters/" + url.PathEscape(lane) + "/" + url.PathEscape(clusterID) + "/bastion/allowed-ips"
}

// GetBastionAllowedIPs reads the allowlist stored on the cluster's bastion.
// An unknown or out-of-scope cluster is a 404; a cluster of another kind, or
// one without a bastion, is a 409.
func (client *Client) GetBastionAllowedIPs(ctx context.Context, lane, clusterID string) (*BastionAllowedIPs, error) {
	var allowedIPs BastionAllowedIPs
	if err := client.doRequest(ctx, http.MethodGet, bastionAllowedIPsPath(lane, clusterID), nil, &allowedIPs); err != nil {
		return nil, err
	}
	if allowedIPs.BastionAllowedIPs == nil {
		allowedIPs.BastionAllowedIPs = []string{}
	}
	return &allowedIPs, nil
}

// BastionAllowedIPsWrite is the platform's answer to a write: the stored,
// normalised list, the stored posture, and the operation that applies them
// to the bastion. BastionSSHRestricted is nil on a platform that does not
// report it. OperationID is nil when the write scheduled no work (the policy
// already matched, the cluster is stopped, or a running operation covers it).
type BastionAllowedIPsWrite struct {
	BastionAllowedIPs    []string `json:"bastion_allowed_ips"`
	BastionSSHRestricted *bool    `json:"bastion_ssh_restricted"`
	OperationID          *string  `json:"operation_id"`
}

// SetBastionAllowedIPs replaces the allowlist. A list with entries restricts
// SSH to those sources. An empty list opens SSH to every source, unless
// sshRestricted is true, which restricts it to the platform and the private
// networks. A nil sshRestricted sends no such member, and a platform that
// does not know the member ignores it. The platform applies the change to
// the bastion in the background, as the answered operation.
func (client *Client) SetBastionAllowedIPs(ctx context.Context, lane, clusterID string, allowedIPs []string, sshRestricted *bool) (*BastionAllowedIPsWrite, error) {
	if allowedIPs == nil {
		allowedIPs = []string{}
	}
	update := bastionAllowedIPsUpdate{BastionAllowedIPs: allowedIPs, BastionSSHRestricted: sshRestricted}
	var written BastionAllowedIPsWrite
	if err := client.doRequest(ctx, http.MethodPut, bastionAllowedIPsPath(lane, clusterID), update, &written); err != nil {
		return nil, err
	}
	return &written, nil
}
