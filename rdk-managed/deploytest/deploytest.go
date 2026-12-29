// Package deploytest sends requests to an environment that has just been deployed, for the
// tests in deploy-tests/. The pipeline runs those after each deployment (DD-45), and
// rdk-managed/pipeline/deploy-tests.sh runs them on a laptop. Anywhere else they are skipped,
// as there is nothing to send a request to.
//
// rdk copies this package, byte for byte, into rdk-managed/, so edits made there are lost.
// It is also a real package in rdk's own module, so that it is compiled and tested here.
package deploytest

import (
	"os"
	"testing"
)

// The types of environment, for EnvironmentType.
const (
	Dev   = "dev"
	Stage = "stage"
	Prod  = "prod"
)

// What deploy-tests.sh sets. The first says that there is something to test, so that if any
// other is missing the test fails, and is not skipped.
const (
	runningVariable         = "RDK_DEPLOY_TESTS"
	environmentVariable     = "RDK_ENVIRONMENT"
	environmentTypeVariable = "RDK_ENVIRONMENT_TYPE"
)

// Environment is the name of the environment that is being tested, such as dev.
func Environment(t testing.TB) string {
	t.Helper()
	return value(t, environmentVariable)
}

// EnvironmentType is the type of the environment that is being tested: Dev, Stage or Prod. A
// test that writes can use it to keep out of production.
func EnvironmentType(t testing.TB) string {
	t.Helper()
	switch typ := value(t, environmentTypeVariable); typ {
	case Dev, Stage, Prod:
		return typ
	default:
		t.Fatalf("%s is %q, which is no type of environment", environmentTypeVariable, typ)
		return ""
	}
}

// value is what deploy-tests.sh gave a variable. It skips the test if that is not running.
func value(t testing.TB, name string) string {
	t.Helper()
	if os.Getenv(runningVariable) == "" {
		t.Skip("this tests an environment that is deployed: the pipeline runs it, and so does rdk-managed/pipeline/deploy-tests.sh <environment>")
	}
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("%s is not set, so this cannot test the environment: run it with rdk-managed/pipeline/deploy-tests.sh", name)
	}
	return v
}
