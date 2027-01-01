package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/jarrod-lowe/jmail-core/internal/madeup/browsermail"
	"github.com/jarrod-lowe/jmail-core/internal/reset"
	"github.com/jarrod-lowe/jmail-core/internal/testlogin"
	"github.com/jarrod-lowe/jmail-core/typekit"
)

// resetCore empties core's table and files in test, except for who has which account and address, and deletes the search
// indexes. It counts first, and removes nothing until the operator types the environment's name. At the end it stores the
// message of the browser tests.
func resetCore(ctx context.Context, args []string, out io.Writer, o outside) error {
	flags := flag.NewFlagSet("reset", flag.ContinueOnError)
	env := flags.String("env", "", "the environment, which can only be test")
	dry := flags.String("dry-run", "", "1 or true to only count")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 { // or a -dry-run after it would go unseen
		return errors.New("reset takes only -env and -dry-run")
	}
	if *env != testlogin.Env {
		return errors.New("ENV can only be test, as this deletes the messages")
	}
	dryRun, err := isDryRun(*dry)
	if err != nil {
		return err
	}
	bucket, err := o.bucket(*env)
	if err != nil {
		return err
	}
	cfg, err := o.connect(ctx, *env)
	if err != nil {
		return err
	}
	stores := reset.New(cfg, "jmail-core-"+*env+"-main", bucket, "jmail-core-"+*env+"-search")
	found, err := stores.Count(ctx)
	if err != nil {
		return err
	}
	if found.Nothing() {
		_, err := fmt.Fprintf(out, "There is nothing to remove. Rows that stay: %d.\n", found.Kept)
		return err
	}
	show(out, found)
	if dryRun {
		_, err := fmt.Fprintln(out, "This was a dry run, so nothing was removed.")
		return err
	}
	fmt.Fprintf(out, "The files can't be brought back. Type %s to remove all of that: ", *env)
	if !typed(ctx, o.in, *env) {
		fmt.Fprintln(out)
		return fmt.Errorf("nothing was removed, as nobody typed %s", *env)
	}
	removed, err := stores.Remove(ctx)
	if ctx.Err() != nil {
		return errors.New("some of it may be gone: running this again carries on")
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(out, `Removed: %d rows, %d versions of files and delete markers, and %d search indexes.
A type registers again by itself, when it next starts or sends a message.
An account gets a search index again with its next message.
To see that core still works: make sample ENV=%s
`, removed.RowCount(), removed.VersionCount(), removed.Indexes, *env)
	return storeBrowserMail(ctx, out, func() (*typekit.Client, error) { return o.typeClient(ctx, cfg, *env) })
}

// storeBrowserMail stores the message that jmail-web's browser test opens. Else that test would fail until core's next
// deployment, whose tests store it too.
func storeBrowserMail(ctx context.Context, out io.Writer, connect func() (*typekit.Client, error)) error {
	missing := func(err error) error {
		return fmt.Errorf("the reset worked, but the browser tests' message is missing, and core's next deployment puts it back: %s", explain(err))
	}
	client, err := connect()
	if err != nil {
		return missing(err)
	}
	_, ok, err := browsermail.Store(ctx, client)
	if err != nil {
		return missing(err)
	}
	says := "The browser tests' message is stored again."
	if !ok {
		says = "The browser tests have no account yet, so their message isn't stored. Core's next deployment makes both."
	}
	_, err = fmt.Fprintln(out, says)
	return err
}

// isDryRun takes only what is surely one or the other, so that a typing mistake never deletes anything.
func isDryRun(value string) (bool, error) {
	switch value {
	case "1", "true":
		return true, nil
	case "", "0", "false":
		return false, nil
	}
	return false, errors.New("DRY_RUN can only be 1 or true, to count and remove nothing, or 0, false or left out")
}

func show(out io.Writer, found reset.Found) {
	fmt.Fprintln(out, "This would go:")
	for _, kind := range slices.Sorted(maps.Keys(found.Rows)) {
		fmt.Fprintf(out, "%8d  %s\n", found.Rows[kind], kind)
	}
	fmt.Fprintf(out, "%8d  files\n%8d  old versions of files\n%8d  delete markers of files\n", found.Files, found.OldVersions, found.Markers)
	fmt.Fprintf(out, "%8d  search indexes\n", found.Indexes)
	fmt.Fprintf(out, "Rows that stay: %d, which say who has which account and address.\n", found.Kept)
}

// typed says whether the next line is exactly the word. It stops waiting when the command is stopped.
func typed(ctx context.Context, in io.Reader, word string) bool {
	answer := make(chan bool, 1)
	go func() {
		line, err := bufio.NewReader(in).ReadString('\n')
		answer <- err == nil && line == word+"\n"
	}()
	select {
	case <-ctx.Done():
		return false
	case yes := <-answer:
		return yes && ctx.Err() == nil
	}
}

// filesBucket is the name of the environment's bucket for files, as rdk gives it. AWS's account and Region are in it, so
// it is never shown.
func filesBucket(env string) (string, error) {
	place, err := deployedTo(env)
	if err != nil {
		return "", err
	}
	file, err := os.ReadFile("rdk-managed/terraform/environments/" + env + ".tfvars.json")
	if err != nil {
		return "", err
	}
	var settings struct {
		Names struct{ Files struct{ Name string } }
	}
	if err := json.Unmarshal(file, &settings); err != nil {
		return "", errors.New("rdk's names for the environment can't be read")
	}
	name := strings.NewReplacer("{account}", place.Account, "{region}", place.Region).Replace(settings.Names.Files.Name)
	if name == "" || place.Account == "" || place.Region == "" || strings.ContainsAny(name, "{}") {
		return "", errors.New("rdk's files don't say what the bucket for files is called")
	}
	return name, nil
}
