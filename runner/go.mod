module github.com/codedone-organization/m-factory/runner

go 1.26.6

require (
	github.com/codedone-organization/m-factory/shared v0.0.0-20261228161028-4ca6f08cce06
	github.com/codedone-organization/m-factory/testkit v0.0.0-00010101000000-000000000000
	github.com/spf13/cobra v1.10.2
)

require (
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/spf13/pflag v1.1.0 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
)

replace (
	github.com/codedone-organization/m-factory/shared => ../shared
	github.com/codedone-organization/m-factory/testkit => ../testkit
)
