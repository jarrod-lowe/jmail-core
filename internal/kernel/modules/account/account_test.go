package account

import (
	"reflect"
	"testing"
	"time"
)

func TestRead(t *testing.T) {
	if got := Read(nil); !reflect.DeepEqual(got, map[string]any{"timeZone": "Pacific/Auckland", "dayStartsAt": 7.0}) {
		t.Errorf("it gives %v", got)
	}
	if _, err := time.LoadLocation(TimeZone); err != nil {
		t.Error(err)
	}
}
