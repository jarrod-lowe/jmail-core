package commit

import (
	"context"
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func TestEditingARowInPlaceChangesNothingElse(t *testing.T) {
	c := New(dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config()), tableName, "a1", Nobody)
	full := func() rows.Item {
		i := item("P", "x")
		i["list"] = &types.AttributeValueMemberL{Value: []types.AttributeValue{rows.Text("was")}}
		i["map"] = &types.AttributeValueMemberM{Value: rows.Item{"in": rows.Text("was")}}
		i["set"] = &types.AttributeValueMemberSS{Value: []string{"was"}}
		return i
	}
	edit := func(i rows.Item) {
		i["list"].(*types.AttributeValueMemberL).Value[0].(*types.AttributeValueMemberS).Value = "edited"
		i["map"].(*types.AttributeValueMemberM).Value["in"] = rows.Text("edited")
		i["set"].(*types.AttributeValueMemberSS).Value[0] = "edited"
		if stamp, ok := i[rev].(*types.AttributeValueMemberS); ok {
			stamp.Value = "edited"
		}
	}
	must(t, c.Do(t.Context(), func(_ context.Context, tx *Tx) error {
		i := full()
		tx.PutUnread(i)
		edit(i) // too late to be saved
		tx.Log(nil)
		return nil
	}))
	must(t, c.Do(t.Context(), func(ctx context.Context, tx *Tx) error {
		for range 3 {
			got, err := tx.Get(ctx, "P", "x")
			if err != nil {
				return err
			}
			want := full()
			want[rev] = got[rev]
			if !reflect.DeepEqual(got, want) || str(got, rev) == "edited" {
				t.Errorf("Get gave %v", got)
			}
			edit(got)
		}
		tx.Delete("P", "x") // refused if the edited rev is what it checks
		tx.Log(nil)
		return nil
	}))
}

func TestCopyKeepsEveryKind(t *testing.T) {
	i := rows.Item{
		"s": rows.Text("a"), "n": number(1), "b": &types.AttributeValueMemberB{Value: []byte("a")},
		"bool": &types.AttributeValueMemberBOOL{Value: true}, "null": &types.AttributeValueMemberNULL{Value: true},
		"ss": &types.AttributeValueMemberSS{Value: []string{"a"}}, "ns": &types.AttributeValueMemberNS{Value: []string{"1"}},
		"bs": &types.AttributeValueMemberBS{Value: [][]byte{[]byte("a")}},
		"l":  &types.AttributeValueMemberL{Value: []types.AttributeValue{rows.Text("a")}},
		"m":  &types.AttributeValueMemberM{Value: rows.Item{"a": rows.Text("a")}},
	}
	if got := copyItem(i); !reflect.DeepEqual(got, i) {
		t.Errorf("the copy is %v", got)
	}
	if copyItem(nil) != nil {
		t.Error("the copy of no row is a row")
	}
}
