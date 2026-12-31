package forum

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/section"
)

// 分区：把版块归成几组，导航和选版块的下拉框里一组一个小标题。只管怎么排，没有自己的页面和权限。

// MaxSectionName 是分区名字最多几个字。
const MaxSectionName = 30

// Sections 返回所有分区，按 position 排序。
func (s *Service) Sections(ctx context.Context) ([]*ent.Section, error) {
	return s.db.Section.Query().Order(section.ByPosition(), section.ByID()).All(ctx)
}

// SectionsOf 是 bs 里的版块用到的分区。大多数站没有分区，这时不查数据库。
func (s *Service) SectionsOf(ctx context.Context, bs []*ent.Board) ([]*ent.Section, error) {
	if !slices.ContainsFunc(bs, func(b *ent.Board) bool { return b.SectionID != 0 }) {
		return nil, nil
	}
	return s.Sections(ctx)
}

// sortBySection 把版块按分区排好：没有分区的在最前面，后面按分区的顺序，同一个分区里保持原来的顺序。
// 分区已经不在了的版块当作没有分区。
func sortBySection(bs []*ent.Board, secs []*ent.Section) {
	at := map[int]int{}
	for i, x := range secs {
		at[x.ID] = i + 1
	}
	for _, b := range bs {
		if at[b.SectionID] == 0 {
			b.SectionID = 0
		}
	}
	slices.SortStableFunc(bs, func(a, b *ent.Board) int { return cmp.Compare(at[a.SectionID], at[b.SectionID]) })
}

// checkSection 整理并检查分区的名字。
func checkSection(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	switch n := utf8.RuneCountInString(name); {
	case n == 0:
		return "", FormError{"name": "err.name_empty"}
	case n > MaxSectionName:
		return "", FormError{"name": "err.section_name"}
	}
	return name, nil
}

// sectionNameFree 说明这个名字还没有别的分区在用。
func sectionNameFree(ctx context.Context, tx *ent.Tx, name string, self int) error {
	taken, err := tx.Section.Query().Where(section.Name(name), section.IDNEQ(self)).Exist(ctx)
	if err != nil {
		return err
	}
	if taken {
		return FormError{"name": "err.section_taken"}
	}
	return nil
}

// CreateSection 新建分区（管理员）。position 是 0 时排在最后。
func (s *Service) CreateSection(ctx context.Context, name string, position int) (*ent.Section, error) {
	name, err := checkSection(name)
	if err != nil {
		return nil, err
	}
	var x *ent.Section
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if err := sectionNameFree(ctx, tx, name, 0); err != nil {
			return err
		}
		if position == 0 {
			last, err := tx.Section.Query().Order(ent.Desc(section.FieldPosition)).First(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			position = 10
			if last != nil {
				position = last.Position + 10
			}
		}
		now := s.Now()
		x, err = tx.Section.Create().SetName(name).SetPosition(position).SetCreatedAt(now).SetUpdatedAt(now).Save(ctx)
		if err != nil {
			return err
		}
		return s.logBy(ctx, tx, modLog{action: modlog.ActionSectionAdd, subject: x.Name})
	})
	if ent.IsConstraintError(err) { // 连点了两下，或者两个管理员同时建：上面看的时候那个还没提交
		return nil, FormError{"name": "err.section_taken"}
	}
	return x, err
}

// UpdateSection 改分区的名字和顺序（管理员）。
func (s *Service) UpdateSection(ctx context.Context, id int, name string, position int) (*ent.Section, error) {
	name, err := checkSection(name)
	if err != nil {
		return nil, err
	}
	var x *ent.Section
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if err := sectionNameFree(ctx, tx, name, id); err != nil {
			return err
		}
		old, err := tx.Section.Get(ctx, id)
		if err != nil {
			return err
		}
		if x, err = tx.Section.UpdateOneID(id).SetName(name).SetPosition(position).SetUpdatedAt(s.Now()).Save(ctx); err != nil || old.Name == name {
			return err
		}
		return s.logBy(ctx, tx, modLog{action: modlog.ActionSectionEdit, subject: name, detail: old.Name + " → " + name})
	})
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if ent.IsConstraintError(err) {
		return nil, FormError{"name": "err.section_taken"}
	}
	return x, err
}

// Section 按 ID 查分区。
func (s *Service) Section(ctx context.Context, id int) (*ent.Section, error) {
	x, err := s.db.Section.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return x, err
}

// DeleteSection 删掉分区（管理员）。里面的版块和帖子都还在，只是变成没有分区。
func (s *Service) DeleteSection(ctx context.Context, id int) error {
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := tx.Board.Update().Where(board.SectionID(id)).SetSectionID(0).SetUpdatedAt(s.Now()).Exec(ctx); err != nil {
			return err
		}
		x, err := tx.Section.Get(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.Section.DeleteOne(x).Exec(ctx); err != nil {
			return err
		}
		return s.logBy(ctx, tx, modLog{action: modlog.ActionSectionDelete, subject: x.Name})
	})
	if ent.IsNotFound(err) {
		return ErrNotFound
	}
	return err
}

// sectionExists 检查版块要放进去的分区在不在，0 是不放进分区。
func sectionExists(ctx context.Context, tx *ent.Tx, id int) error {
	if id == 0 {
		return nil
	}
	ok, err := tx.Section.Query().Where(section.ID(id)).Exist(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return FormError{"section": "err.section_missing"}
	}
	return nil
}
