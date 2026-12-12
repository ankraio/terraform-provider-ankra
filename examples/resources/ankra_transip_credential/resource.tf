resource "ankra_transip_credential" "main" {
  name  = "transip-main"
  login = "example-login"

  # The key pair reaches the whole TransIP account. Keep the private key out
  # of the repository: read it from a file outside it, or pass it in a
  # sensitive variable.
  private_key = file(pathexpand("~/.config/transip/ankra.key"))
}
