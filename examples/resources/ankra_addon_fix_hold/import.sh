# Holds are imported by hold id (`ankra security addon-fixes holds list`).
# Apply once after the import so the configured removal_reason is recorded
# before a destroy.
terraform import ankra_addon_fix_hold.cert_manager 5d1e8a4c-7b2f-4e3a-9c6d-0f1e2d3c4b5a
