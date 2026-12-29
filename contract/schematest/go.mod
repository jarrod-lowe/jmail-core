module github.com/jarrod-lowe/jmail-core/contract/schematest

go 1.27.5

require (
	github.com/jarrod-lowe/jmail-core/contract v0.0.0
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3
)

require golang.org/x/text v0.45.0 // indirect

replace github.com/jarrod-lowe/jmail-core/contract => ../
