module github.com/codedone-organization/m-factory/shared

go 1.26.6

require (
	github.com/codedone-organization/m-factory/testkit v0.0.0-00010101000000-000000000000
	go.yaml.in/yaml/v3 v3.0.6
)

replace github.com/codedone-organization/m-factory/testkit => ../testkit
