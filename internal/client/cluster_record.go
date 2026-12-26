// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

// importedClusterPath addresses a write on a cluster's own record. The
// platform serves these routes for a cluster of any kind.
func importedClusterPath(clusterID, suffix string) string {
	return "/api/v1/org/clusters/imported/" + url.PathEscape(clusterID) + suffix
}

// RenameCluster renames the cluster in place and answers the name now
// stored. The platform refuses, with 409, a name another cluster holds, a
// cluster connected to a Git repository and a cluster of Ankra Cloud.
func (client *Client) RenameCluster(ctx context.Context, clusterID, name string) (string, error) {
	body := struct {
		Name string `json:"name"`
	}{name}
	var renamed struct {
		Name string `json:"name"`
	}
	if requestError := client.doRequest(ctx, http.MethodPatch, importedClusterPath(clusterID, "/name"), body, &renamed); requestError != nil {
		return "", requestError
	}
	return renamed.Name, nil
}

// SetClusterDescription stores the cluster's description and answers the one
// now stored. An empty description clears it.
func (client *Client) SetClusterDescription(ctx context.Context, clusterID, description string) (string, error) {
	body := struct {
		Description string `json:"description"`
	}{description}
	var stored struct {
		Description *string `json:"description"`
	}
	if requestError := client.doRequest(ctx, http.MethodPatch, importedClusterPath(clusterID, "/description"), body, &stored); requestError != nil {
		return "", requestError
	}
	if stored.Description == nil {
		return "", nil
	}
	return *stored.Description, nil
}

// SetClusterArchived archives the cluster or brings it back, and answers
// since when it is archived (nil when it is not). Both ways are idempotent.
func (client *Client) SetClusterArchived(ctx context.Context, clusterID string, isArchived bool) (*string, error) {
	body := struct {
		Archived bool `json:"archived"`
	}{isArchived}
	var stored struct {
		ArchivedAt *string `json:"archived_at"`
	}
	if requestError := client.doRequest(ctx, http.MethodPatch, importedClusterPath(clusterID, "/archive"), body, &stored); requestError != nil {
		return nil, requestError
	}
	return stored.ArchivedAt, nil
}

// ClusterAIInsightsSettings is whether Ankra's AI looks at a cluster on its
// own, and until when that is paused. A write always sets both: a nil
// PausedUntil ends a pause.
type ClusterAIInsightsSettings struct {
	Enabled     bool    `json:"ai_insights_enabled"`
	PausedUntil *string `json:"ai_insights_paused_until"`
}

// SetClusterAIInsightsSettings stores the settings and answers the ones now
// stored.
func (client *Client) SetClusterAIInsightsSettings(ctx context.Context, clusterID string, settings ClusterAIInsightsSettings) (*ClusterAIInsightsSettings, error) {
	var stored ClusterAIInsightsSettings
	if requestError := client.doRequest(ctx, http.MethodPatch, importedClusterPath(clusterID, "/ai-insights/settings"), settings, &stored); requestError != nil {
		return nil, requestError
	}
	return &stored, nil
}

// ClusterAgentToleration is one toleration of the cluster's Ankra agent.
type ClusterAgentToleration struct {
	Key      string  `json:"key"`
	Operator string  `json:"operator"`
	Value    *string `json:"value,omitempty"`
	Effect   string  `json:"effect"`
}

// ClusterAgentTolerations is the whole list of tolerations and how the last
// write reached the agent.
type ClusterAgentTolerations struct {
	Tolerations []ClusterAgentToleration `json:"tolerations"`
	ApplyState  string                   `json:"apply_state"`
}

// GetClusterAgentTolerations reads the tolerations stored for the agent.
func (client *Client) GetClusterAgentTolerations(ctx context.Context, clusterID string) (*ClusterAgentTolerations, error) {
	var stored ClusterAgentTolerations
	if requestError := client.doRequest(ctx, http.MethodGet, organisationClusterPath(clusterID, "/agent/tolerations"), nil, &stored); requestError != nil {
		return nil, requestError
	}
	return &stored, nil
}

// SetClusterAgentTolerations replaces the whole list; an empty one clears it.
func (client *Client) SetClusterAgentTolerations(ctx context.Context, clusterID string, tolerations []ClusterAgentToleration) (*ClusterAgentTolerations, error) {
	if tolerations == nil {
		tolerations = []ClusterAgentToleration{}
	}
	body := struct {
		Tolerations []ClusterAgentToleration `json:"tolerations"`
	}{tolerations}
	var stored ClusterAgentTolerations
	if requestError := client.doRequest(ctx, http.MethodPut, organisationClusterPath(clusterID, "/agent/tolerations"), body, &stored); requestError != nil {
		return nil, requestError
	}
	return &stored, nil
}

// ClusterContextRepository is a repository Ankra's AI reads for context when
// it works on the cluster.
type ClusterContextRepository struct {
	ID         string  `json:"id"`
	Provider   string  `json:"provider"`
	Owner      string  `json:"repo_owner"`
	Repository string  `json:"repo_name"`
	Branch     *string `json:"branch"`
	Note       *string `json:"note"`
}

// ClusterContextRepositoryCreate tags a repository. Branch and Note are left
// out when unset.
type ClusterContextRepositoryCreate struct {
	Provider   string  `json:"provider"`
	Owner      string  `json:"repo_owner"`
	Repository string  `json:"repo_name"`
	Branch     *string `json:"branch,omitempty"`
	Note       *string `json:"note,omitempty"`
}

// ClusterContextRepositoryUpdate is what can change on a tagged repository;
// nil clears.
type ClusterContextRepositoryUpdate struct {
	Branch *string `json:"branch"`
	Note   *string `json:"note"`
}

// ListClusterContextRepositories reads every repository tagged on the
// cluster. The platform shows them only to an unrestricted personal token;
// any other token answers 403.
func (client *Client) ListClusterContextRepositories(ctx context.Context, clusterID string) ([]ClusterContextRepository, error) {
	var listed struct {
		Items []ClusterContextRepository `json:"items"`
	}
	if requestError := client.doRequest(ctx, http.MethodGet, organisationClusterPath(clusterID, "/context-repos"), nil, &listed); requestError != nil {
		return nil, requestError
	}
	return listed.Items, nil
}

// CreateClusterContextRepository tags a repository on the cluster.
func (client *Client) CreateClusterContextRepository(ctx context.Context, clusterID string, create ClusterContextRepositoryCreate) (*ClusterContextRepository, error) {
	var created ClusterContextRepository
	if requestError := client.doRequest(ctx, http.MethodPost, organisationClusterPath(clusterID, "/context-repos"), create, &created); requestError != nil {
		return nil, requestError
	}
	return &created, nil
}

// UpdateClusterContextRepository changes the branch and the note.
func (client *Client) UpdateClusterContextRepository(ctx context.Context, clusterID, repositoryID string, update ClusterContextRepositoryUpdate) (*ClusterContextRepository, error) {
	var updated ClusterContextRepository
	if requestError := client.doRequest(ctx, http.MethodPatch,
		organisationClusterPath(clusterID, "/context-repos/"+url.PathEscape(repositoryID)), update, &updated); requestError != nil {
		return nil, requestError
	}
	return &updated, nil
}

// DeleteClusterContextRepository removes the tag. The repository itself is
// not touched.
func (client *Client) DeleteClusterContextRepository(ctx context.Context, clusterID, repositoryID string) error {
	return client.doRequest(ctx, http.MethodDelete, organisationClusterPath(clusterID, "/context-repos/"+url.PathEscape(repositoryID)), nil, nil)
}
