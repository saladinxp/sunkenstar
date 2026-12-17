-- phpBB 3.3 的表（只留导入用到的列，类型和官方安装脚本一样），加一些各种情况的数据。
-- 3.3 的帖子是 s9e 的 XML；也放了一层 3.0 升级上来的老格式（带 bbcode_uid）。密码都是"旧密码 pass1"。

CREATE TABLE phpbb_users (
  user_id int(10) unsigned NOT NULL AUTO_INCREMENT,
  user_type tinyint(2) NOT NULL DEFAULT '0',
  group_id mediumint(8) unsigned NOT NULL DEFAULT '3',
  username varchar(255) NOT NULL DEFAULT '',
  username_clean varchar(255) NOT NULL DEFAULT '',
  user_password varchar(255) NOT NULL DEFAULT '',
  user_email varchar(100) NOT NULL DEFAULT '',
  user_regdate int(11) unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_groups (
  group_id mediumint(8) unsigned NOT NULL AUTO_INCREMENT,
  group_type tinyint(4) NOT NULL DEFAULT '1',
  group_name varchar(255) NOT NULL DEFAULT '',
  PRIMARY KEY (group_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_user_group (
  group_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  user_id int(10) unsigned NOT NULL DEFAULT '0',
  group_leader tinyint(1) unsigned NOT NULL DEFAULT '0',
  user_pending tinyint(1) unsigned NOT NULL DEFAULT '1'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_banlist (
  ban_id int(10) unsigned NOT NULL AUTO_INCREMENT,
  ban_userid int(10) unsigned NOT NULL DEFAULT '0',
  ban_ip varchar(40) NOT NULL DEFAULT '',
  ban_email varchar(100) NOT NULL DEFAULT '',
  ban_start int(11) unsigned NOT NULL DEFAULT '0',
  ban_end int(11) unsigned NOT NULL DEFAULT '0',
  ban_exclude tinyint(1) unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (ban_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_forums (
  forum_id mediumint(8) unsigned NOT NULL AUTO_INCREMENT,
  parent_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  left_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  right_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  forum_name varchar(255) NOT NULL DEFAULT '',
  forum_desc text NOT NULL,
  forum_desc_uid varchar(8) NOT NULL DEFAULT '',
  forum_password varchar(255) NOT NULL DEFAULT '',
  forum_type tinyint(4) NOT NULL DEFAULT '0',
  PRIMARY KEY (forum_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_acl_options (
  auth_option_id mediumint(8) unsigned NOT NULL AUTO_INCREMENT,
  auth_option varchar(50) NOT NULL DEFAULT '',
  is_global tinyint(1) unsigned NOT NULL DEFAULT '0',
  is_local tinyint(1) unsigned NOT NULL DEFAULT '0',
  founder_only tinyint(1) unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (auth_option_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_acl_groups (
  group_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  forum_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  auth_option_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  auth_role_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  auth_setting tinyint(2) NOT NULL DEFAULT '0'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_acl_roles_data (
  role_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  auth_option_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  auth_setting tinyint(2) NOT NULL DEFAULT '0',
  PRIMARY KEY (role_id, auth_option_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_topics (
  topic_id int(10) unsigned NOT NULL AUTO_INCREMENT,
  forum_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  topic_visibility tinyint(3) NOT NULL DEFAULT '0',
  topic_title varchar(255) NOT NULL DEFAULT '',
  topic_poster int(10) unsigned NOT NULL DEFAULT '0',
  topic_time int(11) unsigned NOT NULL DEFAULT '0',
  topic_status tinyint(3) NOT NULL DEFAULT '0',
  topic_type tinyint(3) NOT NULL DEFAULT '0',
  topic_views mediumint(8) unsigned NOT NULL DEFAULT '0',
  topic_first_post_id int(10) unsigned NOT NULL DEFAULT '0',
  topic_moved_id int(10) unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (topic_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_posts (
  post_id int(10) unsigned NOT NULL AUTO_INCREMENT,
  topic_id int(10) unsigned NOT NULL DEFAULT '0',
  forum_id mediumint(8) unsigned NOT NULL DEFAULT '0',
  poster_id int(10) unsigned NOT NULL DEFAULT '0',
  post_time int(11) unsigned NOT NULL DEFAULT '0',
  post_visibility tinyint(3) NOT NULL DEFAULT '0',
  enable_bbcode tinyint(1) unsigned NOT NULL DEFAULT '1',
  post_subject varchar(255) NOT NULL DEFAULT '',
  post_text mediumtext NOT NULL,
  bbcode_uid varchar(8) NOT NULL DEFAULT '',
  post_attachment tinyint(1) unsigned NOT NULL DEFAULT '0',
  post_edit_time int(11) unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (post_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE phpbb_attachments (
  attach_id int(10) unsigned NOT NULL AUTO_INCREMENT,
  post_msg_id int(10) unsigned NOT NULL DEFAULT '0',
  topic_id int(10) unsigned NOT NULL DEFAULT '0',
  in_message tinyint(1) unsigned NOT NULL DEFAULT '0',
  poster_id int(10) unsigned NOT NULL DEFAULT '0',
  is_orphan tinyint(1) unsigned NOT NULL DEFAULT '1',
  real_filename varchar(255) NOT NULL DEFAULT '',
  mimetype varchar(100) NOT NULL DEFAULT '',
  filetime int(11) unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (attach_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

INSERT INTO phpbb_groups (group_id, group_type, group_name) VALUES
 (1, 3, 'GUESTS'), (2, 3, 'REGISTERED'), (4, 3, 'GLOBAL_MODERATORS'), (5, 3, 'ADMINISTRATORS'), (6, 3, 'BOTS');

-- 用户：游客账号、创始人（bcrypt）、全站版主（phpass）、被封禁的、机器人、没激活的（3.0 转换来的 md5）
INSERT INTO phpbb_users (user_id, user_type, group_id, username, username_clean, user_password, user_email, user_regdate) VALUES
 (1, 2, 1, 'Anonymous', 'anonymous', '', '', 1600000000),
 (2, 3, 5, 'Admin &amp; Co', 'admin &amp; co', '$2y$04$wPyWGTghbYxeW/Gtd0QgGe95sTmcyjS9ijSRtybtgD98sH7QZVrm.', 'admin@example.com', 1600000100),
 (3, 0, 4, 'Moderator', 'moderator', '$H$9abcdefgh772Aq0sdTC.Kgv5MEvZdY1', 'mod@example.com', 1600000200),
 (4, 0, 2, 'Banned', 'banned', '$H$9abcdefgh772Aq0sdTC.Kgv5MEvZdY1', 'banned@example.com', 1600000300),
 (5, 2, 6, 'Googlebot', 'googlebot', '', '', 1600000400),
 (6, 1, 2, 'Inactive', 'inactive', '$CP$991a60c280005acb96447d08c9dc40d2', 'inactive@example.com', 1600000500);
INSERT INTO phpbb_user_group (group_id, user_id, group_leader, user_pending) VALUES
 (5, 2, 0, 0), (2, 2, 0, 0), (4, 3, 0, 0), (2, 3, 0, 0), (2, 4, 0, 0), (5, 4, 0, 1);
INSERT INTO phpbb_banlist (ban_userid, ban_start, ban_end, ban_exclude) VALUES (4, 1600000000, 0, 0);

-- 版块：分类、注册用户通过角色能看的、只有管理员能看的、游客直接能看的、有密码的、链接
INSERT INTO phpbb_forums (forum_id, parent_id, left_id, right_id, forum_name, forum_desc, forum_desc_uid, forum_password, forum_type) VALUES
 (1, 0, 1, 16, 'Category', '', '', '', 0),
 (2, 1, 2, 3, 'General &amp; Chat', '<t>Talk about <B><s>[b]</s>anything<e>[/b]</e></B></t>', '', '', 1),
 (3, 1, 4, 5, 'Staff', '', '', '', 1),
 (4, 1, 6, 7, 'Read only', '[i:zz12]old style[/i:zz12] desc', 'zz12', '', 1),
 (5, 1, 8, 9, 'Locked room', '', '', 'secret', 1),
 (6, 1, 10, 11, 'Our site', '', '', '', 2),
 (7, 1, 12, 13, 'Members', '', '', '', 1),
 (8, 1, 14, 15, 'Never', '', '', '', 1);
INSERT INTO phpbb_acl_options (auth_option_id, auth_option, is_local) VALUES (9, 'f_list', 1), (10, 'f_read', 1);
INSERT INTO phpbb_acl_roles_data (role_id, auth_option_id, auth_setting) VALUES (15, 9, 1), (15, 10, 1), (16, 9, 1), (16, 10, 0);
INSERT INTO phpbb_acl_groups (group_id, forum_id, auth_option_id, auth_role_id, auth_setting) VALUES
 (2, 2, 0, 15, 0), (5, 2, 0, 15, 0),
 (5, 3, 0, 15, 0), (2, 3, 0, 16, 0),
 (1, 4, 10, 0, 1),
 (2, 5, 0, 15, 0),
 (1, 7, 0, 15, 0), (1, 7, 10, 0, 0), (2, 7, 0, 15, 0),
 (1, 8, 10, 0, 0), (2, 8, 0, 15, 0), (2, 8, 10, 0, 0);

-- 主题：置顶的、不公开版块的、锁了的、移动留下的影子、软删除的
INSERT INTO phpbb_topics (topic_id, forum_id, topic_visibility, topic_title, topic_poster, topic_time, topic_status, topic_type, topic_moved_id) VALUES
 (1, 2, 1, 'Hello &quot;world&quot;', 2, 1600001000, 0, 1, 0),
 (2, 3, 1, 'Staff only', 2, 1600002000, 0, 0, 0),
 (3, 4, 1, 'Locked topic', 3, 1600003000, 1, 0, 0),
 (4, 2, 1, 'Locked topic', 3, 1600003000, 2, 0, 3),
 (5, 2, 2, 'Deleted topic', 4, 1600004000, 0, 0, 0);
UPDATE phpbb_topics SET topic_views = 88 WHERE topic_id = 1;

INSERT INTO phpbb_posts (post_id, topic_id, forum_id, poster_id, post_time, post_visibility, enable_bbcode, post_text, bbcode_uid, post_attachment, post_edit_time) VALUES
 (1, 1, 2, 2, 1600001000, 1, 1, '<r><B><s>[b]</s>Hello<e>[/b]</e></B> world <URL url="https://www.phpbb.com/">https://www.phpbb.com/</URL> <E>:)</E><br/>\nSee <URL url="http://bbs.example.com/viewtopic.php?t=3"><s>[url=http://bbs.example.com/viewtopic.php?t=3]</s>topic 3<e>[/url]</e></URL> and <URL url="http://bbs.example.com/viewtopic.php?p=7#p7"><s>[url=http://bbs.example.com/viewtopic.php?p=7#p7]</s>post 7<e>[/url]</e></URL><br/>\n<CODE><s>[code]</s>if (a &lt; b &amp;&amp; c) {}<e>[/code]</e></CODE></r>', 'aaa11111', 0, 1600001500),
 (2, 1, 2, 1, 1600001100, 1, 1, '[b:abc12345]Bold[/b:abc12345] [quote=&quot;Admin &amp; Co&quot;:abc12345]old quote[/quote:abc12345] <!-- s:) --><img src="{SMILIES_PATH}/icon_e_smile.gif" alt=":)" title="Smile" /><!-- s:) --> <!-- m --><a class="postlink" href="http://example.com/a_b_c">http://example.com/a_b_c</a><!-- m -->\n[list:abc12345][*:abc12345]one[/*:m:abc12345][*:abc12345]two[/*:m:abc12345][/list:u:abc12345]\n1 &lt; 2 &amp;&amp; [url=http&#58;//bbs&#46;example&#46;com/viewforum&#46;php?f=4:abc12345]forum 4[/url:abc12345]', 'abc12345', 0, 0),
 (3, 1, 2, 3, 1600001300, 1, 1, '<r><QUOTE author="Admin &amp; Co" post_id="1" time="1600001000" user_id="2"><s>[quote="Admin &amp; Co" post_id=1 time=1600001000 user_id=2]</s>Hello world<e>[/quote]</e></QUOTE>\nLater post</r>', 'bbb22222', 0, 0),
 (4, 1, 2, 3, 1600001200, 1, 1, '<t>Earlier post with *stars* and # hash</t>', '', 0, 0),
 (5, 1, 2, 4, 1600001400, 2, 1, '<t>Soft deleted spam</t>', '', 0, 0),
 (6, 2, 3, 2, 1600002000, 1, 1, '<t>Staff secret</t>', '', 0, 0),
 (7, 3, 4, 3, 1600003000, 1, 1, '<r>Files: <ATTACHMENT filename="a.png" index="1"><s>[attachment=1]</s>a.png<e>[/attachment]</e></ATTACHMENT></r>', 'ccc33333', 1, 0),
 (8, 5, 2, 4, 1600004000, 1, 0, '<t>[b]not bbcode[/b]</t>', '', 0, 0);

INSERT INTO phpbb_attachments (attach_id, post_msg_id, topic_id, in_message, poster_id, is_orphan, real_filename, mimetype, filetime) VALUES
 (1, 7, 3, 0, 3, 0, 'a.png', 'image/png', 100),
 (2, 7, 3, 0, 3, 0, 'b &amp; c.txt', 'text/plain', 200);
