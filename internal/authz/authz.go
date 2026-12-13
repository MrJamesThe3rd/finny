// Package authz answers "may this role do this?" for organization roles.
//
// The model and policy are compiled into the binary, so every install has the
// same matrix and nothing can drift between them. Who holds which role lives
// in the memberships table; this package only knows what each role may do.
//
// Rules that depend on data, such as "an organization keeps at least one
// owner", are not permissions and live with the data in package org.
package authz

import (
	_ "embed"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"github.com/casbin/casbin/v3"
	"github.com/casbin/casbin/v3/model"
	stringadapter "github.com/casbin/casbin/v3/persist/string-adapter"

	"github.com/MrJamesThe3rd/finny/internal/org"
)

var (
	//go:embed model.conf
	modelText string

	//go:embed policy.csv
	policyText string
)

// Permission is one resource and action from policy.csv, such as
// transactions:delete.
type Permission struct {
	Resource string
	Action   string
}

// Perm names a permission.
func Perm(resource, action string) Permission {
	return Permission{Resource: resource, Action: action}
}

// StatusPerm is the permission to move a transaction to status.
func StatusPerm(status string) Permission {
	return Perm("transaction_status:"+status, "set")
}

// MemberPerm is the permission to invite, remove, or change the role of a
// member who holds role. Changing a role from A to B needs both A and B.
func MemberPerm(role org.Role) Permission {
	return Perm("members:"+string(role), "manage")
}

// String is the form the API returns, e.g. "transactions:delete".
func (p Permission) String() string {
	return p.Resource + ":" + p.Action
}

// MarshalText makes a Permission encode as its String form in JSON.
func (p Permission) MarshalText() ([]byte, error) {
	return []byte(p.String()), nil
}

// enforcer is built once from the embedded files. A policy that does not
// load is a build defect, which authz_test.go catches, so it panics.
var enforcer = sync.OnceValue(func() *casbin.SyncedEnforcer {
	m, err := model.NewModelFromString(modelText)
	if err != nil {
		panic(fmt.Sprintf("authz: model: %v", err))
	}

	e, err := casbin.NewSyncedEnforcer(m, stringadapter.NewAdapter(policyLines()))
	if err != nil {
		panic(fmt.Sprintf("authz: policy: %v", err))
	}

	return e
})

// policyLines drops the comments and blank lines policy.csv keeps for people.
func policyLines() string {
	var lines []string

	for _, line := range strings.Split(policyText, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}

	return strings.Join(lines, "\n")
}

// Can reports whether role may perform p. Unknown roles, resources and
// actions are all denied.
func Can(role org.Role, p Permission) bool {
	ok, err := enforcer().Enforce(string(role), p.Resource, p.Action)
	if err != nil {
		slog.Error("authz: enforce failed", "role", role, "permission", p, "error", err)
		return false
	}

	return ok
}

// Permissions lists everything role may do, including what it inherits,
// sorted. The UI uses it to decide which controls to show.
func Permissions(role org.Role) []Permission {
	rules, err := enforcer().GetImplicitPermissionsForUser(string(role))
	if err != nil {
		slog.Error("authz: listing permissions failed", "role", role, "error", err)
		return nil
	}

	seen := map[Permission]bool{}
	perms := []Permission{}

	for _, rule := range rules {
		p := Perm(rule[1], rule[2])
		if !seen[p] {
			seen[p] = true
			perms = append(perms, p)
		}
	}

	sort.Slice(perms, func(i, j int) bool { return perms[i].String() < perms[j].String() })

	return perms
}
