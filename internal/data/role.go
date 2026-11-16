package data

import (
	"context"
	"slices"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/data/ent"
	"github.com/aapeli/suno2api-go/internal/data/ent/role"
	"github.com/aapeli/suno2api-go/internal/data/ent/user"

	"entgo.io/ent/dialect/sql"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

func roleToBiz(po *ent.Role) *biz.Role {
	perms := po.Permissions
	if perms == nil {
		perms = []string{}
	}
	return &biz.Role{
		ID:          po.ID,
		Code:        po.Code,
		Name:        po.Name,
		Description: po.Description,
		IsBuiltin:   po.IsBuiltin,
		IsSuper:     po.IsSuper,
		Permissions: perms,
		CreatedAt:   po.CreatedAt,
		UpdatedAt:   po.UpdatedAt,
	}
}

type roleRepo struct {
	data *Data
}

// NewRoleRepo creates a biz.RoleRepo backed by ent.
func NewRoleRepo(data *Data) biz.RoleRepo {
	return &roleRepo{data: data}
}

func (r *roleRepo) List(ctx context.Context) ([]*biz.Role, error) {
	pos, err := r.data.db.Role.Query().Order(ent.Asc(role.FieldCreatedAt), ent.Asc(role.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	roles := make([]*biz.Role, len(pos))
	for i, po := range pos {
		roles[i] = roleToBiz(po)
	}
	return roles, nil
}

func (r *roleRepo) Get(ctx context.Context, id uuid.UUID) (*biz.Role, error) {
	po, err := r.data.db.Role.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, biz.ErrRoleNotFound
	}
	if err != nil {
		return nil, err
	}
	return roleToBiz(po), nil
}

func (r *roleRepo) GetByCode(ctx context.Context, code string) (*biz.Role, error) {
	po, err := r.data.db.Role.Query().Where(role.CodeEQ(code)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrRoleNotFound
	}
	if err != nil {
		return nil, err
	}
	return roleToBiz(po), nil
}

func (r *roleRepo) GetMany(ctx context.Context, ids []uuid.UUID) ([]*biz.Role, error) {
	ids = uniqueIDs(ids)
	if len(ids) == 0 {
		return []*biz.Role{}, nil
	}
	pos, err := r.data.db.Role.Query().Where(role.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	if len(pos) != len(ids) {
		return nil, biz.ErrUnknownRole
	}
	roles := make([]*biz.Role, len(pos))
	for i, po := range pos {
		roles[i] = roleToBiz(po)
	}
	return roles, nil
}

func (r *roleRepo) Create(ctx context.Context, in *biz.Role) (*biz.Role, error) {
	po, err := r.data.db.Role.Create().
		SetCode(in.Code).
		SetName(in.Name).
		SetDescription(in.Description).
		SetPermissions(in.Permissions).
		Save(ctx)
	if ent.IsConstraintError(err) {
		return nil, biz.ErrRoleCodeTaken
	}
	if err != nil {
		return nil, err
	}
	return roleToBiz(po), nil
}

func (r *roleRepo) Update(ctx context.Context, id uuid.UUID, c biz.RoleChanges) (*biz.Role, error) {
	upd := r.data.db.Role.UpdateOneID(id).
		SetNillableName(c.Name).
		SetNillableDescription(c.Description)
	if c.Permissions != nil {
		upd = upd.SetPermissions(*c.Permissions)
	}
	po, err := upd.Save(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrRoleNotFound
	}
	if err != nil {
		return nil, err
	}
	return roleToBiz(po), nil
}

func (r *roleRepo) Delete(ctx context.Context, id uuid.UUID) error {
	err := r.data.db.Role.DeleteOneID(id).Exec(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrRoleNotFound
	}
	return err
}

func (r *roleRepo) UserCounts(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]int, error) {
	counts := make(map[uuid.UUID]int, len(ids))
	if len(ids) == 0 {
		return counts, nil
	}
	var rows []struct {
		RoleID uuid.UUID `json:"role_id"`
		Count  int       `json:"count"`
	}
	err := r.data.db.Role.Query().
		Where(role.IDIn(ids...)).
		Modify(func(s *sql.Selector) {
			t := sql.Table(user.RolesTable)
			s.Join(t).On(s.C(role.FieldID), t.C(user.RolesPrimaryKey[1])).
				Select(sql.As(s.C(role.FieldID), "role_id"), sql.As(sql.Count("*"), "count")).
				GroupBy(s.C(role.FieldID))
		}).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		counts[row.RoleID] = row.Count
	}
	return counts, nil
}

func uniqueIDs(ids []uuid.UUID) []uuid.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return slices.Compact(out)
}

// builtinRoles exist in every installation; ensureIAM creates them.
var builtinRoles = []struct {
	code, name, description string
	super                   bool
}{
	// Names are data the console shows as is (and admins may rename), so
	// they are seeded in Chinese like the rest of the console.
	{biz.RoleSuperadmin, "超级管理员", "拥有全部权限，不可编辑或删除", true},
	{biz.RoleUser, "用户", "自助注册的账号默认获得此角色", false},
}

// ensureIAM creates missing built-in roles and drops permission codes that
// are no longer declared in biz from every role. Safe to run concurrently.
func ensureIAM(ctx context.Context, db *ent.Client) error {
	for _, b := range builtinRoles {
		err := db.Role.Create().
			SetCode(b.code).
			SetName(b.name).
			SetDescription(b.description).
			SetIsBuiltin(true).
			SetIsSuper(b.super).
			SetPermissions([]string{}).
			OnConflictColumns(role.FieldCode).DoNothing().
			Exec(ctx)
		// DoNothing on an existing row reports "no rows"; that is fine.
		if err != nil && !ent.IsNotFound(err) && !isNoRows(err) {
			return err
		}
	}
	roles, err := db.Role.Query().All(ctx)
	if err != nil {
		return err
	}
	for _, r := range roles {
		kept := slices.DeleteFunc(slices.Clone(r.Permissions), func(c string) bool { return !biz.IsPermissionCode(c) })
		if len(kept) == len(r.Permissions) {
			continue
		}
		if err := db.Role.UpdateOneID(r.ID).SetPermissions(kept).Exec(ctx); err != nil {
			return err
		}
		log.Info("pruned retired permission codes", "role", r.Code, "kept", kept)
	}
	return nil
}
