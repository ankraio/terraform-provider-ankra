// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// maxListPages bounds the paging loop so a platform that keeps reporting more
// pages can never spin forever inside a Terraform read.
const maxListPages = 100

// listPageSize is the largest page the platform accepts, so a full listing
// costs as few round trips as possible.
const listPageSize = 100

// Cluster is one row of a cluster listing. The fields mirror
// ClusterListItemContract in the platform OpenAPI contract.
type Cluster struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	State string `json:"state"`
	// Environment is the cluster's environment label; nil when none is set.
	Environment *string `json:"environment,omitempty"`
	// EnvironmentSource says who chose the label: "person", "automation",
	// "default" when nobody did and the lane's fallback applies, or "unknown".
	EnvironmentSource *string `json:"environment_source,omitempty"`
	// LatestStepError is the newest unrepaired step failure of a cluster
	// that is still creating; nil otherwise.
	LatestStepError *ClusterStepError `json:"latest_step_error,omitempty"`
	// SetupStopped names the operation the setup of a cluster Ankra builds
	// stopped at; nil while the setup is progressing or once it succeeded.
	SetupStopped *ClusterSetupStopped `json:"setup_stopped,omitempty"`
	// DeletedAt is set on a cluster the platform has deleted. A deleted
	// cluster is soft-deleted and never purged, and a listing filtered by
	// cluster_id still returns it (state "stopped"), so a row is only a
	// cluster that exists while this is empty.
	DeletedAt *string `json:"deleted_at,omitempty"`
	// Description is the cluster's free-text description; nil or empty when
	// none is set.
	Description *string `json:"description,omitempty"`
	// ArchivedAt is set while the cluster is archived.
	ArchivedAt *string `json:"archived_at,omitempty"`
	// AIInsightsEnabled says whether Ankra's AI looks at the cluster on its
	// own; nil on a platform that does not report it.
	AIInsightsEnabled *bool `json:"ai_insights_enabled,omitempty"`
	// AIInsightsPausedUntil is the end of a pause of the AI insights. A
	// pause that has passed is still reported.
	AIInsightsPausedUntil *string `json:"ai_insights_paused_until,omitempty"`
}

// IsDeleted reports whether the row is a cluster the platform has deleted.
func (cluster Cluster) IsDeleted() bool {
	return cluster.DeletedAt != nil && *cluster.DeletedAt != ""
}

// ClusterSetupStopped is the failed, critical or cancelled operation a
// cluster's setup stopped at. A cluster keeps its setup state after a failed
// create, so this is what tells a stopped setup from one still progressing.
type ClusterSetupStopped struct {
	ExecutionID  string  `json:"execution_id"`
	Status       string  `json:"status"`
	ErrorExcerpt *string `json:"error_excerpt"`
}

// ClusterStepError names the step a creating cluster is stuck on.
type ClusterStepError struct {
	StepName string `json:"step_name"`
	Message  string `json:"message"`
}

// Pagination is the paging envelope the platform returns alongside a listing.
type Pagination struct {
	TotalCount int `json:"total_count"`
	TotalPages int `json:"total_pages"`
	Page       int `json:"page"`
	PageSize   int `json:"page_size"`
}

// ClusterListResponse mirrors ClusterListResponseContract. The rows arrive
// under "result" - not "clusters"; decoding the wrong key yields an empty
// listing, which reads to Terraform as "every cluster was deleted".
type ClusterListResponse struct {
	Result     []Cluster  `json:"result"`
	Pagination Pagination `json:"pagination"`
}

// listClusterPage fetches a single page of the cluster listing, applying the
// caller's server-side filters.
func (client *Client) listClusterPage(ctx context.Context, query url.Values) (ClusterListResponse, error) {
	var response ClusterListResponse
	path := "/api/v1/clusters?" + query.Encode()
	if err := client.doRequest(ctx, http.MethodGet, path, nil, &response); err != nil {
		return ClusterListResponse{}, err
	}
	return response, nil
}

// ListClusters returns every cluster visible to the authenticated token,
// following the platform's pagination to the end. A single unpaged request
// would stop at the default page size and silently hide the rest.
func (client *Client) ListClusters(ctx context.Context) ([]Cluster, error) {
	clusters := make([]Cluster, 0)
	for page := 1; page <= maxListPages; page++ {
		query := url.Values{}
		query.Set("page", fmt.Sprintf("%d", page))
		query.Set("page_size", fmt.Sprintf("%d", listPageSize))

		response, err := client.listClusterPage(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, cluster := range response.Result {
			if !cluster.IsDeleted() {
				clusters = append(clusters, cluster)
			}
		}

		if isLastClusterPage(page, len(response.Result), response.Pagination) {
			return clusters, nil
		}
	}
	return clusters, nil
}

// isLastClusterPage decides whether paging can stop. It trusts total_pages
// when the platform reports it and otherwise falls back to a short page, so
// the loop terminates even if the pagination envelope is absent.
func isLastClusterPage(page int, rowsOnPage int, pagination Pagination) bool {
	if pagination.TotalPages > 0 {
		return page >= pagination.TotalPages
	}
	return rowsOnPage < listPageSize
}

// GetClusterByID returns the cluster with the given id, or (nil, nil) when it
// no longer exists. The platform filters server-side, so this costs one row
// rather than a full listing of the organisation's estate. For a cluster_id
// filter the platform also returns a deleted cluster, so a deleted row reads
// as gone here: otherwise a destroy waits out its timeout for a cluster that
// is already deleted, and a cluster deleted outside Terraform reads as
// present.
func (client *Client) GetClusterByID(ctx context.Context, clusterID string) (*Cluster, error) {
	if clusterID == "" {
		return nil, nil
	}
	query := url.Values{}
	query.Set("cluster_id", clusterID)
	query.Set("page", "1")
	query.Set("page_size", "1")

	response, err := client.listClusterPage(ctx, query)
	if err != nil {
		return nil, err
	}
	for index := range response.Result {
		if response.Result[index].ID == clusterID && !response.Result[index].IsDeleted() {
			return &response.Result[index], nil
		}
	}
	return nil, nil
}

// GetClusterByName returns the cluster with the given exact name, or
// (nil, nil) when no cluster matches.
func (client *Client) GetClusterByName(ctx context.Context, clusterName string) (*Cluster, error) {
	if clusterName == "" {
		return nil, nil
	}
	query := url.Values{}
	query.Set("cluster_name", clusterName)
	query.Set("page", "1")
	query.Set("page_size", fmt.Sprintf("%d", listPageSize))

	response, err := client.listClusterPage(ctx, query)
	if err != nil {
		return nil, err
	}
	for index := range response.Result {
		if response.Result[index].Name == clusterName && !response.Result[index].IsDeleted() {
			return &response.Result[index], nil
		}
	}
	return nil, nil
}

// DeleteCluster deletes a cluster by name. A 404 is treated as success so
// deletes are idempotent.
func (client *Client) DeleteCluster(ctx context.Context, clusterName string) error {
	path := "/api/v1/clusters/" + url.PathEscape(clusterName)
	return client.doRequest(ctx, http.MethodDelete, path, nil, nil, http.StatusNotFound)
}
