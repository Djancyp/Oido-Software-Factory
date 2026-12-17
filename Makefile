include .env

.PHONY: certs

certs: ## locally-trusted TLS cert for $(DOMAIN) via mkcert
	mkcert -install
	mkcert -cert-file docker/traefik/certs/local.pem -key-file docker/traefik/certs/local-key.pem "$(DOMAIN)" "*.$(DOMAIN)"
