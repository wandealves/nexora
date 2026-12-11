// Package gen contém o código gerado a partir de api/openapi.yaml.
// Não edite api.gen.go: rode `go generate ./...` (ou `make gen`).
package gen

//go:generate go tool oapi-codegen -config ../../../api/oapi-codegen.yaml ../../../api/openapi.yaml
