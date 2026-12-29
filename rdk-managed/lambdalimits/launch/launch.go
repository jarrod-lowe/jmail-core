// Package launch starts a Lambda's program without the function's own credentials.
//
// It is all of the zip's bootstrap, the program that Lambda starts. The function is another
// program beside it. Go runs package variables and init functions before main, so nothing
// in a program can keep the credentials from them, once they are in its environment. This
// one has no code of the user's. For the same reason it imports only the standard library.
//
// The credentials go through a pipe to package lambdalimits, in the function.
//
// rdk copies this package, byte for byte, into rdk-managed/, so edits made there are lost.
// Then it cannot import the packages beside it, nor they this one, as a user's module has
// another path. So pipeVariable is also in lambdalimits, and a test compares the two.
package launch

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// pipeVariable tells the function the number of the pipe with the credentials.
const pipeVariable = "RDK_LAMBDALIMITS_PIPE"

// credentialVariables names every variable that an AWS SDK can get credentials from. The
// function takes none of them. Package lambdalimits embeds the same file.
//
//go:embed variables.txt
var credentialVariables string

// Start replaces this process with the program of the given name, which has to be in the
// same directory as this one. It takes AWS's credentials out of the environment, and passes
// them through a pipe. It does not return. If anything is missing it ends the process, with
// an error in the log.
func Start(program string) {
	err := start(program)
	slog.New(slog.NewJSONHandler(os.Stdout, nil)).Error("lambda start-up failed", "error", fmt.Sprintf("start the function without its credentials: %v", err))
	os.Exit(1)
}

// start returns only an error.
func start(program string) error {
	path, err := beside(program)
	if err != nil {
		return err
	}
	var values []string
	for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"} {
		value := os.Getenv(name)
		if value == "" {
			return fmt.Errorf("%s is not set: this needs the credentials that Lambda puts in the environment", name)
		}
		values = append(values, value)
	}
	secret, err := json.Marshal(values)
	if err != nil {
		return errors.New("the credentials cannot be written as JSON")
	}
	return run(path, secret, append(withoutCredentials(os.Environ()), "AWS_EC2_METADATA_DISABLED=true"))
}

// beside is the path of a program in this one's directory, whatever the working directory is.
func beside(program string) (string, error) {
	if program == "." || program == ".." || program != filepath.Base(program) {
		return "", fmt.Errorf("%q is not a plain file name", program)
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find this program: %w", err)
	}
	return filepath.Join(filepath.Dir(self), program), nil
}

func withoutCredentials(environ []string) []string {
	drop := append(strings.Fields(credentialVariables), pipeVariable, "AWS_EC2_METADATA_DISABLED") // start sets that
	return slices.DeleteFunc(slices.Clone(environ), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return slices.Contains(drop, name)
	})
}
