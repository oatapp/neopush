// Package authz defines isolated principal models and tenant RBAC helpers
// for the Admin Dashboard and Tenant Portal control planes.
package authz

import "context"

const (
	// RoleOwner has full tenant management privileges including app creation, secret rotation, and team RBAC.
	RoleOwner = "owner"
	// RoleOperator can configure vendor credentials, webhooks, templates, and send/cancel pushes.
	RoleOperator = "operator"
	// RoleViewer has read-only access to apps, tasks, funnels, traces, and audit logs.
	RoleViewer = "viewer"
)

type ctxKeyAdmin struct{}
type ctxKeyTenant struct{}

// AdminPrincipal represents an authenticated platform administrator.
type AdminPrincipal struct {
	AdminID   int64
	Username  string
	Email     string
	SessionID string
	CSRFToken string
}

// TenantPrincipal represents an authenticated human user in the Tenant Portal.
type TenantPrincipal struct {
	UserID      int64
	Email       string
	Name        string
	SessionID   string
	CSRFToken   string
	Memberships map[int64]string // tenantID -> role (owner | operator | viewer)
}

// WithAdmin attaches an AdminPrincipal to ctx.
func WithAdmin(ctx context.Context, p AdminPrincipal) context.Context {
	return context.WithValue(ctx, ctxKeyAdmin{}, p)
}

// AdminFromContext extracts the AdminPrincipal attached to ctx.
func AdminFromContext(ctx context.Context) (AdminPrincipal, bool) {
	p, ok := ctx.Value(ctxKeyAdmin{}).(AdminPrincipal)
	return p, ok
}

// WithTenant attaches a TenantPrincipal to ctx.
func WithTenant(ctx context.Context, p TenantPrincipal) context.Context {
	return context.WithValue(ctx, ctxKeyTenant{}, p)
}

// TenantFromContext extracts the TenantPrincipal attached to ctx.
func TenantFromContext(ctx context.Context) (TenantPrincipal, bool) {
	p, ok := ctx.Value(ctxKeyTenant{}).(TenantPrincipal)
	return p, ok
}

func roleRank(role string) int {
	switch role {
	case RoleOwner:
		return 3
	case RoleOperator:
		return 2
	case RoleViewer:
		return 1
	default:
		return 0
	}
}

// ValidRole reports whether role is one of owner, operator, or viewer.
func ValidRole(role string) bool {
	return roleRank(role) > 0
}

// RoleSatisfies reports whether actual grants at least the privileges of required.
func RoleSatisfies(actual, required string) bool {
	req := roleRank(required)
	return req > 0 && roleRank(actual) >= req
}

// CanAccessTenant reports whether p holds at least minRole in tenantID.
func CanAccessTenant(p TenantPrincipal, tenantID int64, minRole string) bool {
	role, ok := p.Memberships[tenantID]
	if !ok {
		return false
	}
	return RoleSatisfies(role, minRole)
}
