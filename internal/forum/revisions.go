package forum

import (
	"context"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/postrevision"
	"sunkenstar/internal/ent/user"
)

// EditGrace 是发帖后作者自己改错字的宽限时间：这段时间里改（还没被标过"已编辑"）不存旧版本，也不标"已编辑"。
// 版主改别人的帖子不算。
const EditGrace = 5 * time.Minute

// CanSeeHistory 表示 u 能看这层楼的编辑历史：作者本人，或者管得了这个版块的版主。
// 别人只看得到"已编辑"和时间——改掉的内容里可能有作者后悔贴出来的东西。删掉的楼层只有版主能看。
func CanSeeHistory(u *ent.User, t *ent.Thread, p *ent.Post) bool {
	switch {
	case u == nil:
		return false
	case CanModerateThread(u, t):
		return true
	case p.DeletedAt != nil || t.DeletedAt != nil:
		return false
	}
	return p.AuthorID == u.ID
}

// Version 是一层楼的一个版本。
type Version struct {
	No       int       // 第几版，从 1 开始
	RevID    int       // 旧版本在 post_revisions 里的 ID（恢复时用）；现在的版本是 0
	Title    string    // 这一版的主题标题，只有 1 楼有
	Body     string    // 这一版的 Markdown 原文
	EditorID int       // 写出这一版的人：第 1 版是作者，后面是做那次编辑的人
	At       time.Time // 这一版出现的时间
}

// History 是一层楼的编辑历史。
type History struct {
	Post     *ent.Post
	Thread   *ent.Thread
	Versions []Version // 从旧到新，最后一个是现在的样子
	// Lost 表示标着"已编辑"却没有旧版本：有编辑历史之前改的，或者从旧论坛导入的。
	Lost bool
	// Editors 是写出各个版本的人（用户 ID → 用户）。
	Editors map[int]*ent.User
}

// Current 是现在的版本。
func (h *History) Current() Version { return h.Versions[len(h.Versions)-1] }

// PostHistory 返回一层楼的编辑历史，只有作者和版主能看（见 CanSeeHistory）。
func (s *Service) PostHistory(ctx context.Context, viewer *ent.User, postID int) (*History, error) {
	p, t, err := s.PostFor(ctx, postID, viewer)
	if err != nil {
		return nil, err
	}
	if !CanSeeHistory(viewer, t, p) {
		if p.DeletedAt != nil || t.DeletedAt != nil {
			return nil, ErrNotFound
		}
		return nil, ErrForbidden
	}
	revs, err := s.db.PostRevision.Query().
		Where(postrevision.PostID(p.ID)).
		Order(ent.Asc(postrevision.FieldCreatedAt), ent.Asc(postrevision.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	h := &History{Post: p, Thread: t, Versions: make([]Version, 0, len(revs)+1)}
	by, at := p.AuthorID, p.CreatedAt
	for i, r := range revs {
		h.Versions = append(h.Versions, Version{No: i + 1, RevID: r.ID, Title: r.Title, Body: r.Body, EditorID: by, At: at})
		by, at = r.EditorID, r.CreatedAt
	}
	cur := Version{No: len(revs) + 1, Body: p.Body, EditorID: by, At: at}
	if p.Floor == 1 {
		cur.Title = t.Title
	}
	h.Versions = append(h.Versions, cur)
	h.Lost = p.EditedAt != nil && len(revs) == 0
	ids := make([]int, 0, len(h.Versions))
	for _, v := range h.Versions {
		ids = append(ids, v.EditorID)
	}
	us, err := s.db.User.Query().Where(user.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	h.Editors = make(map[int]*ent.User, len(us))
	for _, u := range us {
		h.Editors[u.ID] = u
	}
	return h, nil
}

// RestoreRevision 把一层楼改回某个旧版本（1 楼连标题一起）。就是用旧内容再编辑一次：
// 权限和 EditPost 一样，现在的内容也会存成一个旧版本，改回去还能再改回来。
func (s *Service) RestoreRevision(ctx context.Context, actor *ent.User, postID, revID int) (*ent.Post, error) {
	r, err := s.db.PostRevision.Get(ctx, revID)
	if ent.IsNotFound(err) || (err == nil && r.PostID != postID) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p, t, err := s.PostFor(ctx, postID, actor)
	if err != nil {
		return nil, err
	}
	title := r.Title
	if p.Floor == 1 && title == "" {
		title = t.Title
	}
	return s.EditPost(ctx, actor, postID, title, r.Body)
}
