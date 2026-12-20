package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// 分类状态（migrations.md：smallint + 静态枚举）。
const (
	CategoryStatusEnabled  int16 = 1
	CategoryStatusDisabled int16 = 2
)

const (
	CategoryNameMaxRunes = 50
	categoryTreeLockSQL  = "content:category-tree"
)

var (
	ErrCategoryNotFound        = errors.New("content: category not found")
	ErrCategoryParentNotFound  = errors.New("content: category parent not found")
	ErrCategoryCycle           = errors.New("content: category cycle")
	ErrCategoryNotEmpty        = errors.New("content: category not empty")
	ErrCategoryNameInvalid     = errors.New("content: category name invalid")
	ErrCategoryStatusInvalid   = errors.New("content: category status invalid")
	ErrCategoryVersionConflict = errors.New("content: category version conflict")
)

// CategoryNotEmptyError 携带阻止删除的子分类/文章数量（adapters 输出 details）。
type CategoryNotEmptyError struct {
	Children int
	Articles int
}

func (e *CategoryNotEmptyError) Error() string {
	return fmt.Sprintf("content: category not empty (children=%d articles=%d)", e.Children, e.Articles)
}

func (e *CategoryNotEmptyError) Unwrap() error { return ErrCategoryNotEmpty }

// Category 是无限层级分类（单分类模型；parent_id 空=根）。
type Category struct {
	ID        string
	ParentID  string
	Name      string
	SortOrder int
	Status    int16
	Version   int
	CreatedAt time.Time
	UpdatedAt time.Time
	CreatedBy string
	UpdatedBy string
}

// CategoryNode 是管理端/客户端树投影。
type CategoryNode struct {
	Category
	ArticleCount int
	Children     []*CategoryNode
}

// NormalizeCategoryName 去空白并校验长度。
func NormalizeCategoryName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > CategoryNameMaxRunes {
		return "", ErrCategoryNameInvalid
	}
	return name, nil
}

// ValidCategoryStatus 校验分类状态。
func ValidCategoryStatus(status int16) bool {
	return status == CategoryStatusEnabled || status == CategoryStatusDisabled
}

// ValidateCategory 校验分类字段（创建/更新共用）。
func ValidateCategory(c *Category) error {
	name, err := NormalizeCategoryName(c.Name)
	if err != nil {
		return err
	}
	c.Name = name
	if !ValidCategoryStatus(c.Status) {
		return ErrCategoryStatusInvalid
	}
	if c.ParentID != "" && c.ParentID == c.ID {
		return ErrCategoryCycle
	}
	return nil
}

// CategoryTreeLockKey 返回分类树变更的 PG advisory lock 键（repo 事务用）。
func CategoryTreeLockKey() string { return categoryTreeLockSQL }
