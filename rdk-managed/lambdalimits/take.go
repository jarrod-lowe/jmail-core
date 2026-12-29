package lambdalimits

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// pipeVariable is the same as in package launch, which says why it is there twice.
const pipeVariable = "RDK_LAMBDALIMITS_PIPE"

//go:embed launch/variables.txt
var credentialVariables string

// maxSecret is how much is read from the pipe. It is what a pipe usually holds, and far more
// than Lambda allows for the environment.
const maxSecret = 64 << 10

// hidden is the function's own credentials. Nothing exported may give them away.
var hidden atomic.Pointer[aws.Credentials]

// TakeCredentials takes the function's own credentials from the pipe of package launch,
// which started this program, and keeps them for New. Call it before anything else in main.
//
// It ends the process, with an error in the log, if there is no pipe, or if there are
// credentials in the environment, where package variables and init functions have seen them.
func TakeCredentials() {
	if err := take(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stdout, nil)).Error("lambda start-up failed", "error", fmt.Sprintf("take the credentials: %v", err))
		os.Exit(1)
	}
}

func take() error {
	if hidden.Load() != nil {
		return errors.New("TakeCredentials was called twice")
	}
	number, ok := os.LookupEnv(pipeVariable)
	if !ok {
		return errors.New("this program was not started by its launcher, which is the bootstrap beside it")
	}
	if err := os.Unsetenv(pipeVariable); err != nil {
		return fmt.Errorf("clear %s: %w", pipeVariable, err)
	}
	for _, name := range strings.Fields(credentialVariables) {
		if _, ok := os.LookupEnv(name); ok {
			return fmt.Errorf("%s is in the environment, and the launcher takes it out", name)
		}
	}
	secret, err := receive(number)
	if err != nil {
		return err
	}
	// The errors must not quote what was in the pipe.
	var values []string
	if json.Unmarshal(secret, &values) != nil || len(values) != 3 || values[0] == "" || values[1] == "" || values[2] == "" {
		return errors.New("what is in the pipe is not a set of credentials")
	}
	hidden.Store(&aws.Credentials{AccessKeyID: values[0], SecretAccessKey: values[1], SessionToken: values[2], Source: "lambdalimits"})
	return nil
}
