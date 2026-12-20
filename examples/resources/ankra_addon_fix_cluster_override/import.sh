# A cluster's own level is imported by cluster id. Apply once after the
# import so the configured removal_reason is recorded before a destroy.
terraform import ankra_addon_fix_cluster_override.payments 3f2b1a90-0c4d-4e5f-8a7b-1c2d3e4f5a6b
