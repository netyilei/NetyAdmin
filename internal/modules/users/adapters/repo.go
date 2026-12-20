// repo.go：users 持久化（PG——用户表；email/username/phone 唯一约束查重）。
package adapters

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/modules/users/domain"
)

// UserRepo 实现 application.UserRepo（PG）。
// phone 应用层加密（AES-256-GCM）+ 盲索引（HMAC——等值查询/唯一约束）；
// email/username 明文（email 发邮件/唯一；username 可检索）。
type UserRepo struct {
	pool *database.Pool
	pii  *primitives.PIIKeys // 缺失=phone 读写 fail-closed
}

// NewUserRepo 创建（pii=primitives.DerivePIIKeys 产物）。
func NewUserRepo(pool *database.Pool, pii *primitives.PIIKeys) *UserRepo {
	return &UserRepo{pool: pool, pii: pii}
}

const userCols = `id, email, username, phone, password_hash, status, token_version, created_at, updated_at`

// scanUser 扫描并解密 phone（密文→明文；解密失败 fail-closed 返错）。
func (r *UserRepo) scanUser(row interface{ Scan(...any) error }) (*domain.User, error) {
	var u domain.User
	if err := row.Scan(&u.ID, &u.Email, &u.Username, &u.Phone, &u.PasswordHash,
		&u.Status, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt); err != nil {
		return nil, err
	}
	phone, err := r.pii.DecryptPII(u.Phone)
	if err != nil {
		return nil, fmt.Errorf("users: decrypt phone: %w", err)
	}
	u.Phone = phone
	return &u, nil
}

// isUnique 判定唯一约束冲突（PG 23505）。
func isUnique(err error) bool { return database.IsUniqueViolation(err) }

// notFound 精确分流（R3/D1——DB 故障不得伪装 NotFound；storage isNoRows 同模式）。
func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrUserNotFound
	}
	return err
}

// Create 实现 application.UserRepo（phone 加密 + 盲索引落库）。
func (r *UserRepo) Create(ctx context.Context, u *domain.User) error {
	encPhone, err := r.pii.EncryptPII(u.Phone)
	if err != nil {
		return wrap("encrypt phone", err)
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO users
		(id, email, username, phone, phone_bidx, password_hash, status, token_version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		u.ID, u.Email, u.Username, encPhone, r.pii.BlindIndex(u.Phone), u.PasswordHash, u.Status, u.TokenVersion, u.CreatedAt, u.UpdatedAt)
	if isUnique(err) {
		switch {
		case strings.Contains(err.Error(), "uk_users_username"):
			return domain.ErrUsernameTaken
		case strings.Contains(err.Error(), "uk_users_phone_bidx"):
			return domain.ErrPhoneTaken
		default:
			return domain.ErrEmailTaken
		}
	}
	if err != nil {
		return wrap("create user", err)
	}
	return nil
}

// GetByID 实现 application.UserRepo。
func (r *UserRepo) GetByID(ctx context.Context, id string) (*domain.User, error) {
	u, err := r.scanUser(r.pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users WHERE id=$1`, id))
	if err != nil {
		return nil, notFound(err) // R3/D1：pgx.ErrNoRows 精确分流——DB 故障原样上抛
	}
	return u, nil
}

// GetByEmail 实现 application.UserRepo。
func (r *UserRepo) GetByEmail(ctx context.Context, email string) (*domain.User, error) {
	u, err := r.scanUser(r.pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users WHERE email=$1`, email))
	if err != nil {
		return nil, notFound(err) // R3/D1：pgx.ErrNoRows 精确分流——DB 故障原样上抛
	}
	return u, nil
}

// GetByUsername 实现 application.UserRepo。
func (r *UserRepo) GetByUsername(ctx context.Context, username string) (*domain.User, error) {
	u, err := r.scanUser(r.pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users WHERE username=$1`, username))
	if err != nil {
		return nil, notFound(err) // R3/D1：pgx.ErrNoRows 精确分流——DB 故障原样上抛
	}
	return u, nil
}

// GetByPhone 实现 application.UserRepo（盲索引等值查询；空号=未设置恒无命中）。
func (r *UserRepo) GetByPhone(ctx context.Context, phone string) (*domain.User, error) {
	bidx := r.pii.BlindIndex(phone)
	if bidx == "" {
		return nil, domain.ErrUserNotFound
	}
	u, err := r.scanUser(r.pool.QueryRow(ctx,
		`SELECT `+userCols+` FROM users WHERE phone_bidx=$1`, bidx))
	if err != nil {
		return nil, notFound(err) // R3/D1：pgx.ErrNoRows 精确分流——DB 故障原样上抛
	}
	return u, nil
}

// GetByIDs 批量按 ID 取用户（目录批量查询面——单次 WHERE id = ANY；解密口径同单查）。
func (r *UserRepo) GetByIDs(ctx context.Context, ids []string) ([]*domain.User, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := r.pool.Query(ctx, `SELECT `+userCols+` FROM users WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, wrap("get users by ids", err)
	}
	defer rows.Close()
	out := make([]*domain.User, 0, len(ids))
	for rows.Next() {
		u, err := r.scanUser(rows)
		if err != nil {
			return nil, wrap("scan users by ids", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// TokenVersionByID 窄查询（鉴权链版本核对——不加载/解密 PII 列）。
func (r *UserRepo) TokenVersionByID(ctx context.Context, id string) (int64, error) {
	var tv int64
	err := r.pool.QueryRow(ctx, `SELECT token_version FROM users WHERE id = $1`, id).Scan(&tv)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, domain.ErrUserNotFound
		}
		return 0, wrap("token version", err)
	}
	return tv, nil
}

// UpdateUsername 实现 application.UserRepo。
func (r *UserRepo) UpdateUsername(ctx context.Context, id, username string) error {
	tag, err := r.pool.Exec(ctx,
		`UPDATE users SET username=$2, updated_at=now() WHERE id=$1`, id, username)
	if err != nil {
		if isUnique(err) {
			return domain.ErrUsernameTaken
		}
		return wrap("update username", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrUserNotFound
	}
	return nil
}

// UpdatePhone 实现 application.UserRepo（加密 + 盲索引落库）。
func (r *UserRepo) UpdatePhone(ctx context.Context, id, phone string) error {
	encPhone, err := r.pii.EncryptPII(phone)
	if err != nil {
		return wrap("encrypt phone", err)
	}
	tag, err := r.pool.Exec(ctx,
		`UPDATE users SET phone=$2, phone_bidx=$3, updated_at=now() WHERE id=$1`, id, encPhone, r.pii.BlindIndex(phone))
	if err != nil {
		if isUnique(err) {
			return domain.ErrPhoneTaken
		}
		return wrap("update phone", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrUserNotFound
	}
	return nil
}

// SetStatus 实现 application.UserRepo。
func (r *UserRepo) SetStatus(ctx context.Context, id string, status int16) error {
	tag, err := r.pool.Exec(ctx,
		`UPDATE users SET status=$2, updated_at=now() WHERE id=$1`, id, status)
	if err != nil {
		return wrap("set status", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrUserNotFound
	}
	return nil
}

// SetTokenVersion 实现 application.UserRepo（版本推进——禁用/敏感变更）。
func (r *UserRepo) SetTokenVersion(ctx context.Context, id string, version int64) error {
	tag, err := r.pool.Exec(ctx,
		`UPDATE users SET token_version=$2, updated_at=now() WHERE id=$1`, id, version)
	if err != nil {
		return wrap("set token version", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrUserNotFound
	}
	return nil
}

// List 实现 application.UserRepo。
func (r *UserRepo) List(ctx context.Context, offset, limit int) ([]*domain.User, int, error) {
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&total); err != nil {
		return nil, 0, wrap("count users", err)
	}
	rows, err := r.pool.Query(ctx, `SELECT `+userCols+` FROM users
		ORDER BY created_at DESC OFFSET $1 LIMIT $2`, offset, limit)
	if err != nil {
		return nil, 0, wrap("list users", err)
	}
	defer rows.Close()
	var out []*domain.User
	for rows.Next() {
		u, err := r.scanUser(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, u)
	}
	return out, total, rows.Err()
}

func wrap(op string, err error) error {
	return fmt.Errorf("users: %s: %w", op, err)
}
