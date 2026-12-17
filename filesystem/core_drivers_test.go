package filesystem

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/yekern/axon/config"
)

func TestCoreLocalDriverRoundTrip(t *testing.T) {
	st := newLocalAt(config.StorageDisk{Path: "/files"}, "https://example.test", t.TempDir())
	ctx := context.Background()
	payload := "core-local-payload"
	if err := st.Put(ctx, "nested/object.txt", strings.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatalf("Put: %v", err)
	}
	rc, err := st.Get(ctx, "nested/object.txt")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(got) != payload {
		t.Fatalf("Get = %q, %v", got, err)
	}
	info, err := st.Stat(ctx, "nested/object.txt")
	if err != nil || info.Size != int64(len(payload)) {
		t.Fatalf("Stat = %+v, %v", info, err)
	}
	if ok, err := st.Exists(ctx, "nested/object.txt"); err != nil || !ok {
		t.Fatalf("Exists = %v, %v", ok, err)
	}
	if list, err := st.List(ctx, "nested/", 10); err != nil || len(list) != 1 || list[0].Key != "nested/object.txt" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if err := st.Delete(ctx, "nested/object.txt"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if ok, err := st.Exists(ctx, "nested/object.txt"); err != nil || ok {
		t.Fatalf("Exists after delete = %v, %v", ok, err)
	}
	if _, err := (localDriver{}).Open(config.StorageDisk{ACL: "private"}, ""); err == nil {
		t.Fatal("local driver ACL should be rejected")
	}
}
