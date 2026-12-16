package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"
	"idp-platform/development-plan/internal/domain"
)

func (a *app) validateAttachmentIDs(ctx context.Context, tx pgx.Tx, owner string, ids []string) error {
	if len(ids) > 30 {
		return errInput
	}
	for _, id := range ids {
		if !uuid(id) {
			return errInput
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM attachments WHERE id=$1 AND (plan_id=$2 OR program_id=$2))", id, owner).Scan(&exists); err != nil {
			return err
		} else if !exists {
			return errForbidden
		}
	}
	return nil
}
func (a *app) validateMaterials(ctx context.Context, tx pgx.Tx, owner string, c domain.Content) error {
	for _, s := range c.Stages {
		for _, t := range s.Tasks {
			if len(t.Links) > 30 {
				return errInput
			}
			for _, link := range t.Links {
				if !validLink(link) {
					return errInput
				}
			}
			if err := a.validateAttachmentIDs(ctx, tx, owner, t.Attachments); err != nil {
				return err
			}
		}
	}
	return nil
}
func (a *app) fileAccess(r *http.Request, write bool) (string, error) {
	if strings.Contains(r.URL.Path, "/programs/") {
		allowed, err := a.scope(r)
		if err != nil {
			return "", err
		}
		var author string
		var published, archived bool
		err = a.db.QueryRow(r.Context(), "SELECT author_id::text,published,archived FROM programs WHERE id=$1", r.PathValue("id")).Scan(&author, &published, &archived)
		if err != nil {
			return "", err
		}
		if write && (!allowed.IsManager || author != allowed.ActorID || archived) {
			return "", errForbidden
		}
		if !write && (!allowed.IsManager && !allowed.CatalogAdmin || author != allowed.ActorID && (!published || archived)) {
			return "", errForbidden
		}
		return allowed.ActorID, nil
	}
	p, err := loadPlan(r.Context(), a.db, r.PathValue("id"), false)
	if err != nil {
		return "", err
	}
	allowed, err := a.planAccess(r, p)
	if err != nil {
		return "", err
	}
	if write && (p.Status == "completed" || p.Status == "cancelled" || !allowed.CanAssess && (!allowed.CanSelf || p.Status != "active")) {
		return "", errForbidden
	}
	return allowed.ActorID, nil
}
func (a *app) upload(w http.ResponseWriter, r *http.Request, _ access) {
	actor, err := a.fileAccess(r, true)
	if err != nil {
		problem(w, r, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 11<<20)
	if err = r.ParseMultipartForm(10 << 20); err != nil {
		problem(w, r, errInput)
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		problem(w, r, errInput)
		return
	}
	defer file.Close()
	name := path.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
	if !textValid(name, 200) || strings.ContainsAny(name, "\r\n") || header.Size <= 0 || header.Size > 10<<20 {
		problem(w, r, errInput)
		return
	}
	id, err := idFromDB(r.Context(), a.db)
	if err != nil {
		problem(w, r, err)
		return
	}
	key := r.PathValue("id") + "/" + id
	_, err = a.storage.PutObject(r.Context(), "attachments", key, file, header.Size, minio.PutObjectOptions{ContentType: "application/octet-stream"})
	if err != nil {
		problem(w, r, err)
		return
	}
	var planID, programID *string
	owner := r.PathValue("id")
	if strings.Contains(r.URL.Path, "/programs/") {
		programID = &owner
	} else {
		planID = &owner
	}
	// Recheck current scope after object I/O before exposing metadata.
	_, err = a.fileAccess(r, true)
	if err == nil {
		_, err = a.db.Exec(r.Context(), "INSERT INTO attachments(id,plan_id,program_id,author_id,filename,content_type,size,object_key) VALUES($1,$2,$3,$4,$5,'application/octet-stream',$6,$7)", id, planID, programID, actor, name, header.Size, key)
	}
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if cleanup := a.storage.RemoveObject(ctx, "attachments", key, minio.RemoveObjectOptions{}); cleanup != nil {
			slog.Warn("attachment cleanup pending", "attachment_id", id)
		}
		problem(w, r, err)
		return
	}
	respond(w, 201, map[string]any{"id": id, "filename": name, "size": header.Size})
}
func (a *app) download(w http.ResponseWriter, r *http.Request, _ access) {
	actor, accessErr := a.fileAccess(r, false)
	if err := accessErr; err != nil {
		problem(w, r, err)
		return
	}
	if strings.Contains(r.URL.Path, "/programs/") {
		var author string
		var data []byte
		if err := a.db.QueryRow(r.Context(), "SELECT author_id::text,content FROM programs WHERE id=$1", r.PathValue("id")).Scan(&author, &data); err != nil {
			problem(w, r, err)
			return
		}
		if author != actor {
			var content domain.Content
			if err := json.Unmarshal(data, &content); err != nil {
				problem(w, r, err)
				return
			}
			used := false
			for _, s := range content.Stages {
				for _, t := range s.Tasks {
					if contains(t.Attachments, r.PathValue("attachment")) {
						used = true
					}
				}
			}
			if !used {
				problem(w, r, errForbidden)
				return
			}
		}
	}
	var key, name string
	var size int64
	err := a.db.QueryRow(r.Context(), "SELECT object_key,filename,size FROM attachments WHERE id=$1 AND (plan_id=$2 OR program_id=$2)", r.PathValue("attachment"), r.PathValue("id")).Scan(&key, &name, &size)
	if err != nil {
		problem(w, r, err)
		return
	}
	object, err := a.storage.GetObject(r.Context(), "attachments", key, minio.GetObjectOptions{})
	if err != nil {
		problem(w, r, err)
		return
	}
	defer object.Close()
	if _, err = object.Stat(); err != nil {
		problem(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", fmt.Sprint(size))
	if _, err = io.Copy(w, object); err != nil {
		slog.Warn("attachment stream interrupted", "correlation_id", r.Header.Get("X-Request-ID"))
	}
}
func (a *app) copyMaterials(ctx context.Context, tx pgx.Tx, p *plan, actor string) error {
	mapped := map[string]string{}
	for si := range p.Content.Stages {
		for ti := range p.Content.Stages[si].Tasks {
			task := &p.Content.Stages[si].Tasks[ti]
			for i, old := range task.Attachments {
				id, ok := mapped[old]
				if !ok {
					var err error
					id, err = idFromDB(ctx, tx)
					if err != nil {
						return err
					}
					tag, err := tx.Exec(ctx, `INSERT INTO attachments(id,plan_id,author_id,filename,content_type,size,object_key)
 SELECT $1,$2,$3,filename,content_type,size,object_key FROM attachments WHERE id=$4 AND program_id=$5`, id, p.ID, actor, old, p.Source)
					if err != nil {
						return err
					}
					if tag.RowsAffected() != 1 {
						return errForbidden
					}
					mapped[old] = id
				}
				task.Attachments[i] = id
			}
		}
	}
	return nil
}

func (a *app) programAttachments(w http.ResponseWriter, r *http.Request, _ access) {
	actor, err := a.fileAccess(r, false)
	if err != nil {
		problem(w, r, err)
		return
	}
	var author string
	if err = a.db.QueryRow(r.Context(), "SELECT author_id::text FROM programs WHERE id=$1", r.PathValue("id")).Scan(&author); err != nil {
		problem(w, r, err)
		return
	}
	if author != actor {
		problem(w, r, errForbidden)
		return
	}
	var data json.RawMessage
	err = a.db.QueryRow(r.Context(), "SELECT COALESCE(jsonb_agg(jsonb_build_object('id',id,'filename',filename,'size',size) ORDER BY created_at),'[]') FROM attachments WHERE program_id=$1", r.PathValue("id")).Scan(&data)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}

func validLink(link string) bool {
	u, err := url.Parse(link)
	return err == nil && u.Host != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http")
}
