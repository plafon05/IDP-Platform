package main

import "testing"

func TestProgramPermissions(t *testing.T) {
	tests := []struct {
		name                          string
		actor                         access
		published, archived           bool
		read, edit, publish, moderate bool
	}{
		{name: "former manager", actor: access{ActorID: "author"}, published: true},
		{name: "scoped HR after manager revocation", actor: access{ActorID: "author"}},
		{name: "global HR after manager revocation in private archive", actor: access{ActorID: "author", CatalogAdmin: true}},
		{name: "global HR after manager revocation in library", actor: access{ActorID: "author", CatalogAdmin: true}, published: true, read: true, moderate: true},
		{name: "manager and HR in own archive", actor: access{ActorID: "author", IsManager: true, CatalogAdmin: true}, read: true, edit: true, publish: true, moderate: true},
		{name: "manager and HR in another archive", actor: access{ActorID: "other", IsManager: true, CatalogAdmin: true}},
		{name: "manager and HR in library", actor: access{ActorID: "other", IsManager: true, CatalogAdmin: true}, published: true, read: true, moderate: true},
		{name: "another manager in library", actor: access{ActorID: "other", IsManager: true}, published: true, read: true},
		{name: "global HR in archived program", actor: access{ActorID: "other", CatalogAdmin: true}, archived: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := program{Author: "author", Published: tt.published, Archived: tt.archived}
			if p.canRead(tt.actor) != tt.read {
				t.Error("unexpected read permission")
			}
			for action, want := range map[string]bool{
				"edit": tt.edit, "publish": tt.publish, "unpublish": tt.moderate, "archive": tt.moderate, "unknown": false,
			} {
				if p.canRun(tt.actor, action) != want {
					t.Errorf("unexpected permission for %s", action)
				}
			}
		})
	}
}
