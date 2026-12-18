resource "ankra_managed_cluster" "example" {
  provider_name = "aks"
  name          = "aks-prod"
  credential_id = "61262ddf-72db-4745-9a77-2c19961cf2d5"
  location      = "westeurope"

  # The provider's own options, sent under the "aks" key.
  provider_options = jsonencode({
    resource_group  = "rg-ankra"
    private_cluster = false
  })

  # Pools are keyed by name. node_count and autoscaling change in place;
  # adding or removing a key adds or deletes a pool. To change a pool's size,
  # give it a new key: the new pool is added before the old one is deleted.
  node_pools = {
    system = {
      size       = "Standard_D4s_v5"
      node_count = 3
      autoscaling = {
        enabled   = true
        min_count = 3
        max_count = 6
      }
    }
  }

  # A cluster this resource creates is deleted at the provider on destroy;
  # an imported one is only disconnected unless this says otherwise.
  destroy_mode = "delete_provider_cluster"

  # Also wait for the Ankra agent, not just for the provider's build.
  wait_for_agent = true
}

# TransIP Kubernetes (closed beta). The cluster is ordered together with its
# first node pool, so node_pools names at least one.
resource "ankra_managed_cluster" "transip" {
  provider_name      = "transip"
  name               = "transip-prod"
  credential_id      = ankra_transip_credential.main.id
  location           = "ams0" # the availability zone; a pool without zone takes it
  kubernetes_version = "1.36.6"

  node_pools = {
    workers = {
      size       = "node-k4"
      node_count = 3
    }
  }
}

# Ankra Cloud Kubernetes with the API firewall on: the cluster's Kubernetes
# API endpoint accepts connections only from these networks, the cluster's
# own nodes and Ankra. Networks are written in canonical CIDR form
# (203.0.113.7/32 for one address, host bits zero). Changing api_firewall
# updates the cluster in place. Remove the block to stop managing the
# firewall, which leaves it as it is; set enabled = false to open the endpoint.
resource "ankra_managed_cluster" "ankra_cloud" {
  provider_name = "ankracloud_k8s"
  name          = "cloud-prod"
  location      = "se-sto1"

  provider_options = jsonencode({
    control_plane = "production"
  })

  api_firewall = {
    enabled = true
    allowed_networks = [
      "203.0.113.0/24",
      "198.51.100.7/32",
      "2001:db8::/48",
    ]
  }

  # Sizes: `ankra cluster managed options --provider ankracloud_k8s`.
  node_pools = {
    workers = {
      size       = "cloud-native-2c-4g"
      node_count = 3
    }
  }
}
