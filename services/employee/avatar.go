package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

const avatarBucket = "avatars"
const avatarLimit = 5 << 20

func avatarStorage() (*minio.Client, error) {
	endpoint := os.Getenv("EMPLOYEE_MINIO_ENDPOINT")
	if endpoint == "" {
		endpoint = "minio:9000"
	}
	return minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(os.Getenv("EMPLOYEE_MINIO_USER"), os.Getenv("EMPLOYEE_MINIO_PASSWORD"), ""),
		Secure: os.Getenv("EMPLOYEE_MINIO_TLS") == "true", Region: "us-east-1",
	})
}

func readAvatar(file io.Reader) ([]byte, string, error) {
	raw, err := io.ReadAll(io.LimitReader(file, avatarLimit+1))
	if err != nil || len(raw) > avatarLimit {
		return nil, "", errors.New("avatar exceeds size limit or cannot be read")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 2048 || config.Height > 2048 ||
		format != "jpeg" && format != "png" {
		return nil, "", errors.New("invalid avatar image")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}
	var safe bytes.Buffer
	if format == "jpeg" {
		err = jpeg.Encode(&safe, img, &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&safe, img)
	}
	if err != nil || safe.Len() > avatarLimit {
		return nil, "", errors.New("cannot encode avatar within size limit")
	}
	return safe.Bytes(), "image/" + format, nil
}

func (a *app) uploadAvatar(w http.ResponseWriter, r *http.Request, actor identity) {
	r.Body = http.MaxBytesReader(w, r.Body, avatarLimit+8192)
	if err := r.ParseMultipartForm(avatarLimit + 8192); err != nil {
		fail(w, r, 400, "INVALID_AVATAR")
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, _, err := r.FormFile("file")
	if err != nil {
		fail(w, r, 400, "INVALID_AVATAR")
		return
	}
	defer file.Close()
	data, kind, err := readAvatar(file)
	if err != nil {
		fail(w, r, 400, "INVALID_AVATAR")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if err := a.storeAvatar(ctx, actor.EmployeeID, data, kind); err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) storeAvatar(ctx context.Context, employee string, data []byte, kind string) error {
	var key string
	err := a.db.QueryRow(ctx, `INSERT INTO employee_avatars(employee_id,content_type,size) VALUES($1,$2,$3)
 RETURNING object_key`, employee, kind, len(data)).Scan(&key)
	if err != nil {
		return err
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Lock the pending row against cleanup during the upload.
	if err = tx.QueryRow(ctx, "SELECT object_key FROM employee_avatars WHERE object_key=$1 FOR UPDATE", key).Scan(&key); err != nil {
		return err
	}
	if _, err = a.avatars.PutObject(ctx, avatarBucket, key, bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{ContentType: kind, DisableMultipart: true}); err != nil {
		return err
	}
	// Serialize publication of concurrent uploads for this employee.
	if _, err = tx.Exec(ctx, "SELECT id FROM employees WHERE id=$1 FOR NO KEY UPDATE", employee); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE employee_avatars SET status='retired',updated_at=clock_timestamp()
 WHERE employee_id=$1 AND status='ready'`, employee); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE employee_avatars SET status='ready',updated_at=clock_timestamp() WHERE object_key=$1", key); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *app) downloadAvatar(w http.ResponseWriter, r *http.Request, actor identity) {
	id := r.PathValue("id")
	if !uuidField(id) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	if !a.allowed(r.Context(), actor, id) {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	var key, kind string
	var size int
	err := a.db.QueryRow(r.Context(), "SELECT object_key,content_type,size FROM employee_avatars WHERE employee_id=$1 AND status='ready'", id).
		Scan(&key, &kind, &size)
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	object, err := a.avatars.GetObject(ctx, avatarBucket, key, minio.GetObjectOptions{})
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer object.Close()
	data, err := io.ReadAll(io.LimitReader(object, int64(size)+1))
	if err != nil || len(data) != size {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Length", strconv.Itoa(size))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err = w.Write(data); err != nil {
		slog.Debug("Avatar response interrupted")
	}
}

func (a *app) reapAvatar(ctx context.Context) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var key string
	err = tx.QueryRow(ctx, `SELECT object_key FROM employee_avatars
 WHERE status<>'ready' AND updated_at<clock_timestamp()-interval '1 hour'
 ORDER BY updated_at,object_key FOR UPDATE SKIP LOCKED LIMIT 1`).Scan(&key)
	if err != nil {
		return err
	}
	if err = a.avatars.RemoveObject(ctx, avatarBucket, key, minio.RemoveObjectOptions{}); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM employee_avatars WHERE object_key=$1", key); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *app) cleanAvatars(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		for i := 0; i < 25 && ctx.Err() == nil; i++ {
			operation, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := a.reapAvatar(operation)
			cancel()
			if err != nil {
				if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
					slog.Warn("Avatar cleanup pending")
				}
				break
			}
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}
