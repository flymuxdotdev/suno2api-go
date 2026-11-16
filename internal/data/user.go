package data

import (
	"context"
	"fmt"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/data/ent"
	"github.com/aapeli/suno2api-go/internal/data/ent/role"
	"github.com/aapeli/suno2api-go/internal/data/ent/totprecoverycode"
	"github.com/aapeli/suno2api-go/internal/data/ent/user"

	"github.com/google/uuid"
)

func userToBiz(po *ent.User) *biz.User {
	u := &biz.User{
		ID:                  po.ID,
		Email:               po.Email,
		PasswordHash:        po.PasswordHash,
		DisplayName:         po.DisplayName,
		Status:              po.Status,
		EmailVerifiedAt:     po.EmailVerifiedAt,
		TotpSecretEncrypted: po.TotpSecretEncrypted,
		TotpEnabledAt:       po.TotpEnabledAt,
		LastLoginAt:         po.LastLoginAt,
		CreatedAt:           po.CreatedAt,
		UpdatedAt:           po.UpdatedAt,
		Roles:               []*biz.Role{},
	}
	for _, r := range po.Edges.Roles {
		u.Roles = append(u.Roles, roleToBiz(r))
	}
	return u
}

type userRepo struct {
	data *Data
}

// NewUserRepo creates a biz.UserRepo backed by ent.
func NewUserRepo(data *Data) biz.UserRepo {
	return &userRepo{data: data}
}

// withRoles loads roles in a stable order (oldest first).
func withRoles(q *ent.RoleQuery) {
	q.Order(ent.Asc(role.FieldCreatedAt), ent.Asc(role.FieldID))
}

func (r *userRepo) Get(ctx context.Context, id uuid.UUID) (*biz.User, error) {
	po, err := r.data.db.User.Query().Where(user.IDEQ(id)).WithRoles(withRoles).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return userToBiz(po), nil
}

func (r *userRepo) GetByEmail(ctx context.Context, email string) (*biz.User, error) {
	po, err := r.data.db.User.Query().Where(user.EmailEQ(email)).WithRoles(withRoles).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return userToBiz(po), nil
}

func (r *userRepo) List(ctx context.Context, f biz.UserFilter) ([]*biz.User, int, error) {
	q := r.data.db.User.Query()
	if f.Query != "" {
		// ContainsFold escapes LIKE wildcards, so "%" and "_" match literally.
		q = q.Where(user.Or(user.EmailContainsFold(f.Query), user.DisplayNameContainsFold(f.Query)))
	}
	if f.Status != "" {
		q = q.Where(user.StatusEQ(f.Status))
	}
	if f.RoleID != uuid.Nil {
		q = q.Where(user.HasRolesWith(role.IDEQ(f.RoleID)))
	}
	total, err := q.Clone().Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	pos, err := q.WithRoles(withRoles).
		Order(ent.Desc(user.FieldCreatedAt), ent.Desc(user.FieldID)).
		Offset(f.Offset).Limit(f.Limit).
		All(ctx)
	if err != nil {
		return nil, 0, err
	}
	users := make([]*biz.User, len(pos))
	for i, po := range pos {
		users[i] = userToBiz(po)
	}
	return users, total, nil
}

func (r *userRepo) Create(ctx context.Context, u *biz.User, roleIDs []uuid.UUID) (*biz.User, error) {
	po, err := r.data.db.User.Create().
		SetEmail(u.Email).
		SetPasswordHash(u.PasswordHash).
		SetDisplayName(u.DisplayName).
		SetStatus(u.Status).
		SetNillableEmailVerifiedAt(u.EmailVerifiedAt).
		AddRoleIDs(roleIDs...).
		Save(ctx)
	if ent.IsConstraintError(err) {
		return nil, biz.ErrEmailTaken
	}
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, po.ID)
}

func (r *userRepo) Update(ctx context.Context, id uuid.UUID, c biz.UserChanges) (*biz.User, error) {
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		// Serialise changes that could remove the last super user: two
		// concurrent demotions must not both see the other one remaining.
		if _, err := tx.Role.Query().Where(role.IsSuper(true)).ForUpdate().IDs(ctx); err != nil {
			return err
		}
		wasSuper, err := isActiveSuper(ctx, tx, id)
		if err != nil {
			return err
		}
		upd := tx.User.UpdateOneID(id).
			SetNillableDisplayName(c.DisplayName).
			SetNillableStatus(c.Status).
			SetNillablePasswordHash(c.PasswordHash)
		if c.RoleIDs != nil {
			upd = upd.ClearRoles().AddRoleIDs(*c.RoleIDs...)
		}
		if err := upd.Exec(ctx); err != nil {
			if ent.IsNotFound(err) {
				return biz.ErrUserNotFound
			}
			return err
		}
		if !wasSuper {
			return nil
		}
		left, err := tx.User.Query().
			Where(user.StatusEQ(biz.UserActive), user.HasRolesWith(role.IsSuper(true))).
			Count(ctx)
		if err != nil {
			return err
		}
		if left == 0 {
			return biz.ErrLastSuperadmin
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, id)
}

func isActiveSuper(ctx context.Context, tx *ent.Tx, id uuid.UUID) (bool, error) {
	return tx.User.Query().
		Where(user.IDEQ(id), user.StatusEQ(biz.UserActive), user.HasRolesWith(role.IsSuper(true))).
		Exist(ctx)
}

func (r *userRepo) SetPasswordHash(ctx context.Context, id uuid.UUID, hash string) error {
	return notFound(r.data.db.User.UpdateOneID(id).SetPasswordHash(hash).Exec(ctx))
}

func (r *userRepo) SetDisplayName(ctx context.Context, id uuid.UUID, name string) (*biz.User, error) {
	if err := notFound(r.data.db.User.UpdateOneID(id).SetDisplayName(name).Exec(ctx)); err != nil {
		return nil, err
	}
	return r.Get(ctx, id)
}

func (r *userRepo) MarkEmailVerified(ctx context.Context, id uuid.UUID) error {
	return notFound(r.data.db.User.UpdateOneID(id).SetEmailVerifiedAt(time.Now()).Exec(ctx))
}

func (r *userRepo) TouchLastLogin(ctx context.Context, id uuid.UUID) error {
	// Not a profile edit, so updated_at stays.
	_, err := r.data.db.User.Update().Where(user.IDEQ(id)).
		SetLastLoginAt(time.Now()).
		Save(ctx)
	return err
}

func (r *userRepo) EnableTotp(ctx context.Context, id uuid.UUID, secretEncrypted string, codeHashes []string) error {
	return withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		if err := tx.User.UpdateOneID(id).
			SetTotpSecretEncrypted(secretEncrypted).
			SetTotpEnabledAt(time.Now()).
			Exec(ctx); err != nil {
			return notFound(err)
		}
		if _, err := tx.TotpRecoveryCode.Delete().Where(totprecoverycode.UserIDEQ(id)).Exec(ctx); err != nil {
			return err
		}
		builders := make([]*ent.TotpRecoveryCodeCreate, len(codeHashes))
		for i, h := range codeHashes {
			builders[i] = tx.TotpRecoveryCode.Create().SetUserID(id).SetCodeHash(h)
		}
		return tx.TotpRecoveryCode.CreateBulk(builders...).Exec(ctx)
	})
}

func (r *userRepo) DisableTotp(ctx context.Context, id uuid.UUID) error {
	return withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		if err := tx.User.UpdateOneID(id).
			ClearTotpSecretEncrypted().
			ClearTotpEnabledAt().
			Exec(ctx); err != nil {
			return notFound(err)
		}
		_, err := tx.TotpRecoveryCode.Delete().Where(totprecoverycode.UserIDEQ(id)).Exec(ctx)
		return err
	})
}

func (r *userRepo) UseRecoveryCode(ctx context.Context, id uuid.UUID, codeHash string) (bool, error) {
	// One statement, so a code cannot be used twice by concurrent requests.
	n, err := r.data.db.TotpRecoveryCode.Update().
		Where(
			totprecoverycode.UserIDEQ(id),
			totprecoverycode.CodeHashEQ(codeHash),
			totprecoverycode.UsedAtIsNil(),
		).
		SetUsedAt(time.Now()).
		Save(ctx)
	return n == 1, err
}

func (r *userRepo) CountRecoveryCodes(ctx context.Context, id uuid.UUID) (int, error) {
	return r.data.db.TotpRecoveryCode.Query().
		Where(totprecoverycode.UserIDEQ(id), totprecoverycode.UsedAtIsNil()).
		Count(ctx)
}

func (r *userRepo) Roles(ctx context.Context, id uuid.UUID) ([]*biz.Role, error) {
	pos, err := r.data.db.Role.Query().Where(role.HasUsersWith(user.IDEQ(id))).All(ctx)
	if err != nil {
		return nil, err
	}
	roles := make([]*biz.Role, len(pos))
	for i, po := range pos {
		roles[i] = roleToBiz(po)
	}
	return roles, nil
}

// withTx runs fn in a transaction, rolling back on error or panic.
func withTx(ctx context.Context, db *ent.Client, fn func(tx *ent.Tx) error) (err error) {
	tx, err := db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if v := recover(); v != nil {
			_ = tx.Rollback()
			panic(v)
		}
	}()
	if err := fn(tx); err != nil {
		if rerr := tx.Rollback(); rerr != nil {
			return fmt.Errorf("%w (rollback: %v)", err, rerr)
		}
		return err
	}
	return tx.Commit()
}

func notFound(err error) error {
	if ent.IsNotFound(err) {
		return biz.ErrUserNotFound
	}
	return err
}
