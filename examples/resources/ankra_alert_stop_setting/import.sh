# The organisation's own setting.
terraform import ankra_alert_stop_setting.organisation organisation

# The setting of an environment label, or of one cluster.
terraform import ankra_alert_stop_setting.production environment/production
terraform import ankra_alert_stop_setting.load_test cluster/0b6f1d2e-1111-4222-8333-944445555666
