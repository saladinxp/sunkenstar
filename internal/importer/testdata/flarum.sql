-- Flarum 1.x 的表（只留导入用到的列，类型和官方迁移一样），加一些各种情况的数据。
-- 装了 tags、likes、mentions、sticky、lock、suspend、approval 扩展，还有 FoF Byobu（私信讨论）。密码都是"旧密码 pass1"。

CREATE TABLE users (
  id int(10) unsigned NOT NULL AUTO_INCREMENT,
  username varchar(100) NOT NULL,
  email varchar(150) NOT NULL,
  is_email_confirmed tinyint(1) NOT NULL DEFAULT '0',
  password varchar(100) NOT NULL,
  joined_at datetime DEFAULT NULL,
  suspended_until datetime DEFAULT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY users_username_unique (username)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE group_user (
  user_id int(10) unsigned NOT NULL,
  group_id int(10) unsigned NOT NULL,
  PRIMARY KEY (user_id, group_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE tags (
  id int(10) unsigned NOT NULL AUTO_INCREMENT,
  name varchar(100) NOT NULL,
  slug varchar(100) NOT NULL,
  description text,
  color varchar(50) DEFAULT NULL,
  position int(11) DEFAULT NULL,
  parent_id int(10) unsigned DEFAULT NULL,
  is_restricted tinyint(1) NOT NULL DEFAULT '0',
  is_hidden tinyint(1) NOT NULL DEFAULT '0',
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE discussions (
  id int(10) unsigned NOT NULL AUTO_INCREMENT,
  title varchar(200) NOT NULL,
  comment_count int(11) NOT NULL DEFAULT '1',
  created_at datetime NOT NULL,
  user_id int(10) unsigned DEFAULT NULL,
  first_post_id int(10) unsigned DEFAULT NULL,
  hidden_at datetime DEFAULT NULL,
  slug varchar(255) NOT NULL,
  is_private tinyint(1) NOT NULL DEFAULT '0',
  is_approved tinyint(1) NOT NULL DEFAULT '1',
  is_locked tinyint(1) NOT NULL DEFAULT '0',
  is_sticky tinyint(1) NOT NULL DEFAULT '0',
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE discussion_tag (
  discussion_id int(10) unsigned NOT NULL,
  tag_id int(10) unsigned NOT NULL,
  PRIMARY KEY (discussion_id, tag_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE posts (
  id int(10) unsigned NOT NULL AUTO_INCREMENT,
  discussion_id int(10) unsigned NOT NULL,
  number int(10) unsigned DEFAULT NULL,
  created_at datetime NOT NULL,
  user_id int(10) unsigned DEFAULT NULL,
  type varchar(100) DEFAULT NULL,
  content mediumtext,
  edited_at datetime DEFAULT NULL,
  edited_user_id int(10) unsigned DEFAULT NULL,
  hidden_at datetime DEFAULT NULL,
  is_private tinyint(1) NOT NULL DEFAULT '0',
  is_approved tinyint(1) NOT NULL DEFAULT '1',
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE post_likes (
  post_id int(10) unsigned NOT NULL,
  user_id int(10) unsigned NOT NULL,
  created_at datetime DEFAULT NULL,
  PRIMARY KEY (post_id, user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 用户：管理员、版主、被停用的、没有邮箱的
INSERT INTO users (id, username, email, is_email_confirmed, password, joined_at, suspended_until) VALUES
 (1, 'admin', 'admin@example.com', 1, '$2y$04$wPyWGTghbYxeW/Gtd0QgGe95sTmcyjS9ijSRtybtgD98sH7QZVrm.', '2020-09-13 12:26:40', NULL),
 (2, 'cat', 'cat@example.com', 1, '$2y$04$wPyWGTghbYxeW/Gtd0QgGe95sTmcyjS9ijSRtybtgD98sH7QZVrm.', '2020-09-13 12:28:20', NULL),
 (3, 'suspended', 'sus@example.com', 0, '$2y$04$wPyWGTghbYxeW/Gtd0QgGe95sTmcyjS9ijSRtybtgD98sH7QZVrm.', '2020-09-13 12:30:00', '2099-01-01 00:00:00'),
 (4, 'nomail', '', 0, '', NULL, NULL);
INSERT INTO group_user (user_id, group_id) VALUES (1, 1), (2, 4), (3, 3);

-- 标签：中文 slug 的主标签、有子标签的主标签、受限的、次要标签（没有 position）
INSERT INTO tags (id, name, slug, description, position, parent_id, is_restricted) VALUES
 (1, '综合', '综合', '什么都聊', 0, NULL, 0),
 (2, 'Dev', 'dev', NULL, 1, NULL, 0),
 (3, 'Go', 'go', 'Go 语言', 0, 2, 0),
 (4, 'Secret', 'secret', NULL, 2, NULL, 1),
 (5, 'random', 'random', NULL, NULL, NULL, 0),
 (6, 'Staff only', 'staff-only', NULL, NULL, NULL, 1);

-- 讨论：置顶的、在子标签里锁了的、私信、受限标签里的、没打标签的、藏起来的、
-- 在公开的子标签里又打了受限的次要标签的、公开和受限的主标签都打了的（在 Flarum 里这两个游客都看不到）
INSERT INTO discussions (id, title, created_at, user_id, first_post_id, hidden_at, slug, is_private, is_locked, is_sticky) VALUES
 (1, 'Hello <Flarum> & co', '2020-09-13 13:00:00', 1, 1, NULL, 'hello-flarum-co', 0, 0, 1),
 (2, 'Go question', '2020-09-13 14:00:00', 2, 5, NULL, 'go-question', 0, 1, 0),
 (3, 'Private chat', '2020-09-13 15:00:00', 1, 7, NULL, 'private-chat', 1, 0, 0),
 (4, 'Secret stuff', '2020-09-13 16:00:00', 1, 8, NULL, 'secret-stuff', 0, 0, 0),
 (5, 'No tags', '2020-09-13 17:00:00', 3, 9, NULL, 'no-tags', 0, 0, 0),
 (6, 'Hidden', '2020-09-13 18:00:00', 3, 10, '2020-09-14 00:00:00', 'hidden', 0, 0, 0),
 (7, 'Staff notes', '2020-09-13 19:00:00', 1, 11, NULL, 'staff-notes', 0, 0, 0),
 (8, 'Half secret', '2020-09-13 20:00:00', 1, 12, NULL, 'half-secret', 0, 0, 0);
INSERT INTO discussion_tag (discussion_id, tag_id) VALUES (1, 1), (1, 5), (2, 2), (2, 3), (4, 4), (6, 1), (7, 2), (7, 3), (7, 6), (8, 1), (8, 4);

INSERT INTO posts (id, discussion_id, number, created_at, user_id, type, content, edited_at, hidden_at, is_private) VALUES
 (1, 1, 1, '2020-09-13 13:00:00', 1, 'comment', '<r><p><STRONG><s>**</s>粗体<e>**</e></STRONG> <EM><s>*</s>斜体<e>*</e></EM> <C><s>`</s>代码<e>`</e></C> 1 &lt; 2</p>\n\n<p>See <URL url="https://forum.example.com/d/2-go-question/1"><s>[</s>the Go question<e>](https://forum.example.com/d/2-go-question/1)</e></URL></p></r>', '2020-09-13 13:05:00', NULL, 0),
 (2, 1, 2, '2020-09-13 13:10:00', 1, 'discussionStickied', '{"sticky":true}', NULL, NULL, 0),
 (3, 1, 3, '2020-09-13 13:20:00', 2, 'comment', '<r><p><POSTMENTION discussionid="1" displayname="admin" id="1" number="1">@"admin"#p1</POSTMENTION> 同意 <USERMENTION displayname="Suspended User" id="3">@"Suspended User"#3</USERMENTION> <USERMENTION displayname="Gone" id="99">@"Gone"#99</USERMENTION><br/>\n[b]BBCode 也行[/b] [upl-image-preview url=https://forum.example.com/assets/files/a.png]</p></r>', NULL, NULL, 0),
 (4, 1, 4, '2020-09-13 13:30:00', NULL, 'comment', '<t><p>删了号的人说的</p></t>', NULL, NULL, 0),
 (5, 2, 1, '2020-09-13 14:00:00', 2, 'comment', '<r><CODE lang="go"><s>```go</s><i>\n</i>if a &lt; b {\n}<i>\n</i><e>```</e></CODE></r>', NULL, NULL, 0),
 (6, 2, 2, '2020-09-13 14:10:00', 3, 'comment', '<t><p>被藏起来的回复</p></t>', NULL, '2020-09-13 15:00:00', 0),
 (7, 3, 1, '2020-09-13 15:00:00', 1, 'comment', '<t><p>私信</p></t>', NULL, NULL, 0),
 (8, 4, 1, '2020-09-13 16:00:00', 1, 'comment', '<t><p>受限的</p></t>', NULL, NULL, 0),
 (9, 5, 1, '2020-09-13 17:00:00', 3, 'comment', '<r><LIST><LI><s>- </s><p>第一</p></LI>\n<LI><s>- </s><p>第二</p></LI></LIST></r>', NULL, NULL, 0),
 (10, 6, 1, '2020-09-13 18:00:00', 3, 'comment', '<t><p>藏起来的讨论</p></t>', NULL, NULL, 0),
 (11, 7, 1, '2020-09-13 19:00:00', 1, 'comment', '<t><p>管理组的话</p></t>', NULL, NULL, 0),
 (12, 8, 1, '2020-09-13 20:00:00', 1, 'comment', '<t><p>半公开的话</p></t>', NULL, NULL, 0);

INSERT INTO post_likes (post_id, user_id, created_at) VALUES (1, 2, '2020-09-13 13:21:00'), (1, 3, NULL), (3, 1, '2020-09-13 13:25:00'), (7, 2, NULL);
