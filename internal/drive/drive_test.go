package drive_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"testing"

	"3d-vault/internal/drive"
	"3d-vault/internal/drive/drivetest"
)

func TestUploadResumesAndReads(t *testing.T) {
	fake := drivetest.New()
	defer fake.Close()
	c := fake.Client()
	ctx := context.Background()
	drive.SetPieceSize(t, 256<<10)

	data := bytes.Repeat([]byte("3d-vault "), 120_000) // ~1 MiB: varias piezas.
	session, err := c.CreateUploadSession(ctx, "carpeta", "camion.blend", int64(len(data)), map[string]string{"sha256": "x"}, "https://vault.test")
	if err != nil {
		t.Fatal(err)
	}
	fake.FailPieces = 2
	var last int64
	f, err := drive.Upload(ctx, nil, session, bytes.NewReader(data), int64(len(data)), func(n int64) { last = n })
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if f.SHA256Checksum != hex.EncodeToString(sum[:]) || f.Size != int64(len(data)) || last != int64(len(data)) {
		t.Fatalf("archivo subido %+v, progreso %d", f, last)
	}
	if fake.Origins[0] != "https://vault.test" {
		t.Fatalf("Origin %q", fake.Origins[0])
	}

	got, err := c.Get(ctx, f.ID)
	if err != nil || got.Parents[0] != "carpeta" || got.AppProperties["sha256"] != "x" {
		t.Fatalf("Get %+v %v", got, err)
	}
	res, err := c.Open(ctx, f.ID, "bytes=9-17")
	if err != nil {
		t.Fatal(err)
	}
	part, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 206 || string(part) != "3d-vault " {
		t.Fatalf("Range: %d %q", res.StatusCode, part)
	}

	list, err := c.List(ctx, "carpeta")
	if err != nil || len(list) != 1 {
		t.Fatalf("List %v %v", list, err)
	}
	if err := c.Trash(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := c.List(ctx, "carpeta"); len(list) != 0 {
		t.Fatalf("sigue en la lista tras la papelera: %v", list)
	}
	if _, err := c.Open(ctx, "nada", ""); !errors.Is(err, drive.ErrNotFound) {
		t.Fatalf("Open de algo que no existe: %v", err)
	}
	if q, err := c.Quota(ctx); err != nil || q.Limit == 0 {
		t.Fatalf("Quota %+v %v", q, err)
	}
}

func TestUploadEmptyFile(t *testing.T) {
	fake := drivetest.New()
	defer fake.Close()
	c := fake.Client()
	session, err := c.CreateUploadSession(context.Background(), "carpeta", "vacio.txt", 0, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	f, err := drive.Upload(context.Background(), nil, session, bytes.NewReader(nil), 0, nil)
	if err != nil || f.Size != 0 || f.SHA256Checksum == "" {
		t.Fatalf("%+v %v", f, err)
	}
}
