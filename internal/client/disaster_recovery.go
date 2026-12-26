// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

const disasterRecoveryPairsPath = "/api/v1/org/disaster-recovery/pairs"

// DisasterRecoveryPairCreate is a pair as it is asked for. It cannot change
// afterwards.
type DisasterRecoveryPairCreate struct {
	PrimaryClusterID            string  `json:"primary_cluster_id"`
	StandbyClusterID            string  `json:"standby_cluster_id"`
	StackName                   string  `json:"stack_name"`
	DNSRecordID                 *string `json:"dns_record_id,omitempty"`
	StandbyDNSTarget            string  `json:"standby_dns_target,omitempty"`
	HealthCheckURL              string  `json:"health_check_url,omitempty"`
	HealthCheckFailureThreshold *int64  `json:"health_check_failure_threshold,omitempty"`
}

// DisasterRecoveryReadiness is what the platform measured when it was asked.
type DisasterRecoveryReadiness struct {
	SyncStatus                  string   `json:"sync_status"`
	SyncError                   string   `json:"sync_error"`
	StandbyDataAsOf             *string  `json:"standby_data_as_of"`
	RecoveryPointSeconds        *int64   `json:"recovery_point_seconds"`
	LatestPrimaryRestorePointAt *string  `json:"latest_primary_restore_point_at"`
	LastRecoveryTimeSeconds     *int64   `json:"last_recovery_time_seconds"`
	IsFailoverReady             bool     `json:"is_failover_ready"`
	FailoverBlockers            []string `json:"failover_blockers"`
}

// DisasterRecoveryPair links a stack on a primary cluster to a standby of it
// on a second one.
type DisasterRecoveryPair struct {
	ID                          string                    `json:"id"`
	PrimaryClusterID            string                    `json:"primary_cluster_id"`
	StandbyClusterID            string                    `json:"standby_cluster_id"`
	StackName                   string                    `json:"stack_name"`
	ActiveSide                  string                    `json:"active_side"`
	DNSRecordID                 *string                   `json:"dns_record_id"`
	PrimaryDNSTarget            string                    `json:"primary_dns_target"`
	StandbyDNSTarget            string                    `json:"standby_dns_target"`
	HealthCheckURL              string                    `json:"health_check_url"`
	HealthCheckFailureThreshold int64                     `json:"health_check_failure_threshold"`
	FailedOverAt                *string                   `json:"failed_over_at"`
	Readiness                   DisasterRecoveryReadiness `json:"readiness"`
}

// CreateDisasterRecoveryPair records the pair. It moves no data.
func (client *Client) CreateDisasterRecoveryPair(ctx context.Context, create DisasterRecoveryPairCreate) (*DisasterRecoveryPair, error) {
	var pair DisasterRecoveryPair
	if requestError := client.doRequest(ctx, http.MethodPost, disasterRecoveryPairsPath, create, &pair); requestError != nil {
		return nil, requestError
	}
	return &pair, nil
}

// GetDisasterRecoveryPair reads one pair with its readiness.
func (client *Client) GetDisasterRecoveryPair(ctx context.Context, pairID string) (*DisasterRecoveryPair, error) {
	var pair DisasterRecoveryPair
	if requestError := client.doRequest(ctx, http.MethodGet, disasterRecoveryPairsPath+"/"+url.PathEscape(pairID), nil, &pair); requestError != nil {
		return nil, requestError
	}
	return &pair, nil
}

// FindDisasterRecoveryPair reads the pair that protects a stack of the
// primary cluster, or nil when the stack has none.
func (client *Client) FindDisasterRecoveryPair(ctx context.Context, primaryClusterID, stackName string) (*DisasterRecoveryPair, error) {
	var listed struct {
		Pairs []DisasterRecoveryPair `json:"pairs"`
	}
	path := disasterRecoveryPairsPath + "?" + url.Values{"cluster_id": {primaryClusterID}}.Encode()
	if requestError := client.doRequest(ctx, http.MethodGet, path, nil, &listed); requestError != nil {
		return nil, requestError
	}
	for index := range listed.Pairs {
		if listed.Pairs[index].PrimaryClusterID == primaryClusterID && listed.Pairs[index].StackName == stackName {
			return &listed.Pairs[index], nil
		}
	}
	return nil, nil
}

// DeleteDisasterRecoveryPair retires the pair. The standby stack, its data
// and the DNS record stay as they are.
func (client *Client) DeleteDisasterRecoveryPair(ctx context.Context, pairID string) error {
	return client.doRequest(ctx, http.MethodDelete, disasterRecoveryPairsPath+"/"+url.PathEscape(pairID), nil, nil)
}
