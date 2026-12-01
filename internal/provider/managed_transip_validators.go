// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// transIPRefusal is an argument TransIP Kubernetes does not take, and why.
// The platform refuses some of them and drops the others without a word, so
// the plan refuses all of them rather than show a setting that has no effect.
type transIPRefusal struct {
	attribute string
	reason    string
}

// transIPRefusedClusterAttributes are the ankra_managed_cluster arguments a
// TransIP cluster cannot have.
var transIPRefusedClusterAttributes = []transIPRefusal{
	{"cni", "TransIP runs the cluster network and offers no choice of it"},
	{"ha", "TransIP runs the control plane and offers no choice of it"},
	{"cluster_plan", "TransIP runs the control plane and offers no choice of it"},
	{"provider_options", "the platform takes no options of its own for TransIP"},
}

// transIPRefusedPoolAttributes are the node pool arguments a TransIP pool
// cannot have: the node size (a TransIP node spec) fixes the disk, and spot
// capacity is offered for AKS only.
var transIPRefusedPoolAttributes = []transIPRefusal{
	{"root_volume_type", "the node size, a TransIP node spec such as `node-k4`, fixes the disk"},
	{"root_volume_size_gb", "the node size, a TransIP node spec such as `node-k4`, fixes the disk"},
	{"spot", "TransIP sells no spot capacity"},
}

// transIPPoolNameLimit is the longest name a TransIP pool is listed under.
const transIPPoolNameLimit = 40

// transIPListedPoolName is the name the platform lists a TransIP pool
// described as description under (cluster enginekit/managedk8s
// TransIPNodePoolName): lowercase letters and digits, every other run of
// characters one '-', at most 40 characters. The platform describes a pool
// it orders by the pool's name and finds it again by this name, so it refuses
// a name that does not come back unchanged.
func transIPListedPoolName(description string) string {
	var name strings.Builder
	for _, character := range strings.ToLower(strings.TrimSpace(description)) {
		switch {
		case character >= 'a' && character <= 'z', character >= '0' && character <= '9':
			name.WriteRune(character)
		case name.Len() > 0 && !strings.HasSuffix(name.String(), "-"):
			name.WriteByte('-')
		}
	}
	trimmed := strings.Trim(name.String(), "-")
	if len(trimmed) > transIPPoolNameLimit {
		trimmed = strings.TrimRight(trimmed[:transIPPoolNameLimit], "-")
	}
	return trimmed
}

// validateTransIPPoolName refuses a pool name the platform refuses for
// TransIP.
func validateTransIPPoolName(attributePath path.Path, name string, diagnostics *diag.Diagnostics) {
	listed := transIPListedPoolName(name)
	if listed == name && name != "" {
		return
	}
	diagnostics.AddAttributeError(attributePath, "Invalid TransIP node pool name", fmt.Sprintf(
		"%q cannot name a TransIP node pool: use lowercase letters and digits, with single '-' between them, at most %d characters. "+
			"Ankra names a TransIP pool by its description at TransIP, and would list a pool described %q as %q, so the platform refuses the name.",
		name, transIPPoolNameLimit, name, listed))
}

// refuseTransIPAttributes reports every refused argument that is set. An
// unknown value is let through: it is not known to be set.
func refuseTransIPAttributes(refusals []transIPRefusal, valueOf func(attribute string) attr.Value, pathOf func(attribute string) path.Path, diagnostics *diag.Diagnostics) {
	for _, refusal := range refusals {
		value := valueOf(refusal.attribute)
		if value == nil || value.IsNull() || value.IsUnknown() {
			continue
		}
		diagnostics.AddAttributeError(pathOf(refusal.attribute), "Not supported by TransIP",
			fmt.Sprintf("TransIP Kubernetes takes no `%s`: %s. Remove it from the configuration.", refusal.attribute, refusal.reason))
	}
}

// validateTransIPConfigAttributes refuses the refused arguments set at the
// root of a configuration.
func validateTransIPConfigAttributes(ctx context.Context, config tfsdk.Config, refusals []transIPRefusal, diagnostics *diag.Diagnostics) {
	refuseTransIPAttributes(refusals, func(attribute string) attr.Value {
		var value attr.Value
		diagnostics.Append(config.GetAttribute(ctx, path.Root(attribute), &value)...)
		return value
	}, path.Root, diagnostics)
}

// validateTransIPManagedCluster refuses, at plan time, what a TransIP
// cluster and its node_pools cannot have.
func validateTransIPManagedCluster(ctx context.Context, config tfsdk.Config, nodePools types.Map, diagnostics *diag.Diagnostics) {
	validateTransIPConfigAttributes(ctx, config, transIPRefusedClusterAttributes, diagnostics)
	if nodePools.IsNull() || nodePools.IsUnknown() {
		return
	}
	for _, name := range slices.Sorted(maps.Keys(nodePools.Elements())) {
		poolPath := path.Root("node_pools").AtMapKey(name)
		validateTransIPPoolName(poolPath, name, diagnostics)
		pool, isObject := nodePools.Elements()[name].(types.Object)
		if !isObject || pool.IsNull() || pool.IsUnknown() {
			continue
		}
		attributes := pool.Attributes()
		refuseTransIPAttributes(transIPRefusedPoolAttributes,
			func(attribute string) attr.Value { return attributes[attribute] },
			poolPath.AtName, diagnostics)
	}
}
