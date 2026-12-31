// Package repeats knows a request that a client sends again, by the key that it gave the request. "Commits" in DATA-MODEL.md
// says how. Whatever makes the change reads the row of the key in the same commit, and writes it there, so that the row is
// there only if the change is.
package repeats

import (
	"bytes"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	Kept = 24 * time.Hour // how long a repeat is known
	hash = "request"      // in the row, the hash of what was asked for
)

// ErrKeyUsed is the error for a key that came with another request.
var ErrKeyUsed = errors.New("the key was used for another request")

// Hash is the same for two requests that ask for the same. What is asked has to name the call, as a key is for all the calls
// of an account.
func Hash(asked any) ([]byte, error) {
	data, err := json.Marshal(asked, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("a request as JSON: %w", err)
	}
	sum := sha256.Sum256(data)
	return sum[:], nil
}

// Row is the row that remembers a request with this hash. Its key is that of rows.RequestKey, and a call can add to it.
func Row(account, key string, request []byte, now time.Time) rows.Item {
	row := rows.RequestKey(account, key)
	row[hash] = &types.AttributeValueMemberB{Value: request}
	row[rows.TTL] = rows.Number(now.Add(Kept).Unix())
	return row
}

// Is says whether this is the row that an earlier one of the same request left. It fails with ErrKeyUsed if another request
// left it. DynamoDB can take days to remove a row that has expired, so one that is still there counts for nothing.
func Is(row rows.Item, request []byte, now time.Time) (bool, error) {
	if row == nil {
		return false, nil
	}
	expires, _ := row[rows.TTL].(*types.AttributeValueMemberN)
	before, _ := row[hash].(*types.AttributeValueMemberB)
	if expires == nil || before == nil {
		return false, errors.New("the row of a repeated request isn't as core wrote it")
	}
	if at, err := strconv.ParseInt(expires.Value, 10, 64); err != nil || at <= now.Unix() {
		return false, err
	}
	if !bytes.Equal(before.Value, request) {
		return false, ErrKeyUsed
	}
	return true, nil
}
