-- Discuz! X3.4 的表（只留导入用到的列，类型和官方安装脚本一样），加一些各种情况的数据。
-- 密码都是"旧密码 pass1"。

CREATE TABLE pre_common_member (
  uid mediumint(8) unsigned NOT NULL AUTO_INCREMENT,
  email char(40) NOT NULL DEFAULT '',
  username char(15) NOT NULL DEFAULT '',
  password char(32) NOT NULL DEFAULT '',
  status tinyint(1) NOT NULL DEFAULT '0',
  emailstatus tinyint(1) NOT NULL DEFAULT '0',
  adminid tinyint(1) NOT NULL DEFAULT '0',
  groupid smallint(6) unsigned NOT NULL DEFAULT '0',
  groupexpiry int(10) unsigned NOT NULL DEFAULT '0',
  regdate int(10) unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (uid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE pre_common_member_archive LIKE pre_common_member;

-- 新版 UCenter：password 是 varchar(255)，salt 是 varchar(20)（用 password_hash 时盐是空的）
CREATE TABLE pre_ucenter_members (
  uid mediumint(8) unsigned NOT NULL AUTO_INCREMENT,
  username char(15) NOT NULL DEFAULT '',
  password varchar(255) NOT NULL DEFAULT '',
  email char(32) NOT NULL DEFAULT '',
  salt varchar(20) NOT NULL DEFAULT '',
  PRIMARY KEY (uid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE pre_forum_forum (
  fid mediumint(8) unsigned NOT NULL AUTO_INCREMENT,
  fup mediumint(8) unsigned NOT NULL DEFAULT '0',
  type enum('group','forum','sub') NOT NULL DEFAULT 'forum',
  name char(50) NOT NULL DEFAULT '',
  status tinyint(1) NOT NULL DEFAULT '0',
  displayorder smallint(6) NOT NULL DEFAULT '0',
  PRIMARY KEY (fid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE pre_forum_forumfield (
  fid mediumint(8) unsigned NOT NULL DEFAULT '0',
  description text NOT NULL,
  password varchar(12) NOT NULL DEFAULT '',
  viewperm text NOT NULL,
  PRIMARY KEY (fid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE pre_forum_thread (
  tid mediumint(8) unsigned NOT NULL AUTO_INCREMENT,
  fid mediumint(8) unsigned NOT NULL DEFAULT '0',
  posttableid smallint(6) unsigned NOT NULL DEFAULT '0',
  typeid smallint(6) unsigned NOT NULL DEFAULT '0',
  readperm tinyint(3) unsigned NOT NULL DEFAULT '0',
  author char(15) NOT NULL DEFAULT '',
  authorid mediumint(8) unsigned NOT NULL DEFAULT '0',
  subject char(80) NOT NULL DEFAULT '',
  dateline int(10) unsigned NOT NULL DEFAULT '0',
  displayorder tinyint(1) NOT NULL DEFAULT '0',
  closed mediumint(8) unsigned NOT NULL DEFAULT '0',
  digest tinyint(1) NOT NULL DEFAULT '0',
  views int(10) unsigned NOT NULL DEFAULT '0',
  price smallint(6) NOT NULL DEFAULT '0',
  special tinyint(1) NOT NULL DEFAULT '0',
  PRIMARY KEY (tid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 用户组的权限：主题的 readperm 比自己组的 readaccess 大就看不到，7 是游客
CREATE TABLE pre_common_usergroup_field (
  groupid smallint(6) unsigned NOT NULL,
  readaccess tinyint(3) unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (groupid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
INSERT INTO pre_common_usergroup_field (groupid, readaccess) VALUES (1, 200), (7, 1), (10, 10);

-- 主题分类
CREATE TABLE pre_forum_threadclass (
  typeid mediumint(8) unsigned NOT NULL AUTO_INCREMENT,
  fid mediumint(8) unsigned NOT NULL,
  name varchar(255) NOT NULL,
  displayorder mediumint(9) NOT NULL,
  icon varchar(255) NOT NULL,
  moderators tinyint(1) NOT NULL DEFAULT '0',
  PRIMARY KEY (typeid),
  KEY fid (fid, displayorder)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 楼层表在 Discuz 里是 MyISAM：position 在每个主题里自增。
CREATE TABLE pre_forum_post (
  pid int(10) unsigned NOT NULL,
  fid mediumint(8) unsigned NOT NULL DEFAULT '0',
  tid mediumint(8) unsigned NOT NULL DEFAULT '0',
  first tinyint(1) NOT NULL DEFAULT '0',
  author varchar(15) NOT NULL DEFAULT '',
  authorid mediumint(8) unsigned NOT NULL DEFAULT '0',
  subject varchar(80) NOT NULL DEFAULT '',
  dateline int(10) unsigned NOT NULL DEFAULT '0',
  message mediumtext NOT NULL,
  invisible tinyint(1) NOT NULL DEFAULT '0',
  anonymous tinyint(1) NOT NULL DEFAULT '0',
  htmlon tinyint(1) NOT NULL DEFAULT '0',
  bbcodeoff tinyint(1) NOT NULL DEFAULT '0',
  attachment tinyint(1) NOT NULL DEFAULT '0',
  status int(10) NOT NULL DEFAULT '0',
  position int(8) unsigned NOT NULL AUTO_INCREMENT,
  PRIMARY KEY (tid, position),
  UNIQUE KEY pid (pid)
) ENGINE=MyISAM DEFAULT CHARSET=utf8mb4;
-- 帖子分表
CREATE TABLE pre_forum_post_1 LIKE pre_forum_post;

CREATE TABLE pre_forum_attachment (
  aid mediumint(8) unsigned NOT NULL AUTO_INCREMENT,
  tid mediumint(8) unsigned NOT NULL DEFAULT '0',
  pid int(10) unsigned NOT NULL DEFAULT '0',
  uid mediumint(8) unsigned NOT NULL DEFAULT '0',
  tableid tinyint(1) unsigned NOT NULL DEFAULT '0',
  downloads mediumint(8) NOT NULL DEFAULT '0',
  PRIMARY KEY (aid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE pre_forum_attachment_3 (
  aid mediumint(8) unsigned NOT NULL,
  tid mediumint(8) unsigned NOT NULL DEFAULT '0',
  pid int(10) unsigned NOT NULL DEFAULT '0',
  uid mediumint(8) unsigned NOT NULL DEFAULT '0',
  dateline int(10) unsigned NOT NULL DEFAULT '0',
  filename varchar(255) NOT NULL DEFAULT '',
  filesize int(10) unsigned NOT NULL DEFAULT '0',
  attachment varchar(255) NOT NULL DEFAULT '',
  remote tinyint(1) unsigned NOT NULL DEFAULT '0',
  isimage tinyint(1) NOT NULL DEFAULT '0',
  readperm tinyint(3) unsigned NOT NULL DEFAULT '0',
  price smallint(6) unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (aid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE pre_forum_memberrecommend (
  tid mediumint(8) unsigned NOT NULL,
  recommenduid mediumint(8) unsigned NOT NULL,
  dateline int(10) unsigned NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE pre_forum_hotreply_member (
  tid mediumint(8) unsigned NOT NULL,
  pid int(10) unsigned NOT NULL,
  uid mediumint(8) unsigned NOT NULL DEFAULT '0',
  attitude tinyint(1) NOT NULL DEFAULT '0',
  PRIMARY KEY (pid, uid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 用户：管理员、版主、被禁言的（新版 UCenter 的 bcrypt）、邮箱重复没有密码的、归档表里的、只差大小写重名的
INSERT INTO pre_common_member (uid, email, username, password, emailstatus, adminid, groupid, groupexpiry, regdate) VALUES
 (1, 'admin@example.com', '阿猫', 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 1, 1, 1, 0, 1600000000),
 (2, 'night@example.com', '夜猫子', 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 0, 3, 3, 0, 1600000100),
 (3, 'walker@example.com', '路人甲', 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 0, 0, 4, 0, 1600000200),
 (4, 'NIGHT@example.com', 'Bob', 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 0, 0, 10, 0, 1600000300),
 (6, 'bob2@example.com', 'bob', 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 0, 0, 10, 0, 1600000500);
INSERT INTO pre_common_member_archive (uid, email, username, password, emailstatus, adminid, groupid, groupexpiry, regdate) VALUES
 (5, 'sleep@example.com', '沉睡者', 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 1, 0, 10, 0, 1600000400);
INSERT INTO pre_ucenter_members (uid, username, password, email, salt) VALUES
 (1, '阿猫', '4dd419ae72eaeb121cd03c4160d714bf', 'admin@example.com', 'a1B2c3'),
 (2, '夜猫子', '4dd419ae72eaeb121cd03c4160d714bf', 'night@example.com', 'a1B2c3'),
 (3, '路人甲', '$2y$04$wPyWGTghbYxeW/Gtd0QgGe95sTmcyjS9ijSRtybtgD98sH7QZVrm.', 'walker@example.com', ''),
 (5, '沉睡者', '4dd419ae72eaeb121cd03c4160d714bf', 'sleep@example.com', 'a1B2c3'),
 (6, 'bob', '4dd419ae72eaeb121cd03c4160d714bf', 'bob2@example.com', 'a1B2c3');

-- 版块：分区下面公告、灌水（带子版块）、只许管理组看的、隐藏的
INSERT INTO pre_forum_forum (fid, fup, type, name, status, displayorder) VALUES
 (1, 0, 'group', '综合区', 1, 1),
 (2, 1, 'forum', '灌水乐园', 1, 2),
 (3, 2, 'sub', '子版块', 1, 0),
 (4, 1, 'forum', '版主办公室', 1, 3),
 (5, 1, 'forum', '隐藏版', 0, 4),
 (6, 1, 'forum', '公告 &amp; 通知', 1, 1);
INSERT INTO pre_forum_forumfield (fid, description, password, viewperm) VALUES
 (1, '', '', ''), (2, '<b>随便聊</b>，什么都行', '', ''), (3, '', '', ''),
 (4, '', '', '\t1\t2\t3\t'), (5, '', '', ''), (6, '站务', '', '\t1\t7\t10\t');

-- 主题：置顶的、锁了的子版块主题、不公开版块里的、回收站里的、移动留下的、草稿、版块不在了的（帖子分表）、没有楼层的
INSERT INTO pre_forum_thread (tid, fid, posttableid, author, authorid, subject, dateline, displayorder, closed, digest) VALUES
 (1, 2, 0, '阿猫', 1, '第一个主题 &amp; &lt;测试&gt;', 1600001000, 1, 0, 0),
 (2, 3, 0, '夜猫子', 2, '子版块的主题', 1600002000, 0, 1, 2),
 (3, 4, 0, '阿猫', 1, '内部讨论', 1600003000, 0, 0, 0),
 (4, 6, 0, '阿猫', 1, '删掉的公告', 1600004000, -1, 0, 0),
 (5, 2, 0, '夜猫子', 2, '子版块的主题', 1600002000, 0, 2, 0),
 (6, 2, 0, '夜猫子', 2, '草稿', 1600005000, -4, 0, 0),
 (7, 99, 1, '沉睡者', 5, '版块没了的主题', 1600006000, 0, 0, 0),
 (8, 2, 0, '阿猫', 1, '一层楼都没有', 1600007000, 0, 0, 0),
 (9, 2, 0, '阿猫', 1, '要一百的阅读权限', 1600008000, 0, 0, 0);
-- 阅读权限：游客看不到的、游客看得到的（刚好一样）、本来就在不公开的版块里的
UPDATE pre_forum_thread SET readperm = 100 WHERE tid IN (3, 9);
UPDATE pre_forum_thread SET readperm = 1 WHERE tid = 1;

-- 分类：带颜色的、排在前面的、和别的重名的、别的版块的；第一个主题是"讨论"，子版块的主题记着别的版块的分类
INSERT INTO pre_forum_threadclass (typeid, fid, name, displayorder, icon, moderators) VALUES
 (11, 2, '<font color="red">讨论</font>', 2, '', 0), (12, 2, '求助 &amp; 提问', 1, '', 0), (13, 2, '讨论', 3, '', 0), (14, 6, '通知', 0, '', 1);
UPDATE pre_forum_thread SET typeid = 13, views = 321 WHERE tid = 1;
UPDATE pre_forum_thread SET typeid = 12 WHERE tid = 2;

INSERT INTO pre_forum_post (pid, fid, tid, first, author, authorid, dateline, message, invisible, anonymous, htmlon, bbcodeoff, attachment, status, position) VALUES
 (1, 2, 1, 1, '阿猫', 1, 1600001000, '[b]欢迎[/b]来到新论坛 {:1_2:}\n看看[url=thread-2-1-1.html]子版块的主题[/url]和[url=http://bbs.example.com/forum.php?mod=viewthread&tid=7]这个[/url]\n[img]http://bbs.example.com/static/a.png[/img]\n[attach]1[/attach]\n[i=s] 本帖最后由 阿猫 于 2020-9-13 20:30 编辑 [/i]\n1. 不是列表 *也不是强调*', 0, 0, 0, 0, 2, 0, 1),
 (2, 2, 1, 0, '夜猫子', 2, 1600001100, '[quote][size=2][url=forum.php?mod=redirect&goto=findpost&pid=1&ptid=1][color=#999999]阿猫 发表于 2020-9-13 20:30[/color][/url][/size]\n欢迎来到新论坛[/quote]\n来了来了', 0, 0, 0, 0, 0, 0, 2),
 (3, 2, 1, 0, '', 3, 1600001200, '匿名说一句', 0, 1, 0, 0, 0, 0, 3),
 (4, 2, 1, 0, '路人甲', 3, 1600001300, '广告', -5, 0, 0, 0, 0, 0, 4),
 (6, 2, 1, 0, 'Bob', 4, 1600001400, '[b]回复 [url=forum.php?mod=redirect&goto=findpost&pid=2&ptid=1]2#[/url] [i]夜猫子[/i] [/b]\n\n先到的楼层号小', 0, 0, 0, 0, 0, 0, 5),
 (5, 2, 1, 0, '沉睡者', 5, 1600001500, '后到的楼层号大 [b]没写完', 0, 0, 0, 0, 0, 0, 6),
 (7, 3, 2, 1, '夜猫子', 2, 1600002000, '<p>管理员发的 <b>HTML</b></p><p>第二段 &amp; 符号</p>', 0, 0, 1, 0, 0, 0, 1),
 (8, 3, 2, 0, '路人甲', 3, 1600002100, '@阿猫 你看 [color=red]红字[/color] [list][*]一[*]二[/list][hide=100]回帖才能看的地址[/hide]', 0, 0, 0, 0, 0, 0, 2),
 (9, 4, 3, 1, '阿猫', 1, 1600003000, '内部的事', 0, 0, 0, 0, 0, 0, 1),
 (10, 6, 4, 1, '阿猫', 1, 1600004000, '删掉的公告', -1, 0, 0, 0, 0, 0, 1),
 (11, 2, 6, 1, '夜猫子', 2, 1600005000, '草稿内容', -3, 0, 0, 0, 0, 0, 1),
 (14, 2, 9, 1, '阿猫', 1, 1600008000, '只给老会员看的', 0, 0, 0, 0, 0, 0, 1);
INSERT INTO pre_forum_post_1 (pid, fid, tid, first, author, authorid, dateline, message, invisible, anonymous, htmlon, bbcodeoff, attachment, status, position) VALUES
 (12, 99, 7, 1, '沉睡者', 5, 1600006000, '在分表里 [b]不解析[/b]', 0, 0, 0, 1, 0, 0, 1),
 (13, 99, 7, 0, '游客', 0, 1600006100, '游客的回复', 0, 0, 0, 0, 0, 0, 2);

INSERT INTO pre_forum_attachment (aid, tid, pid, uid, tableid) VALUES (1, 1, 1, 1, 3), (2, 1, 1, 1, 3);
INSERT INTO pre_forum_attachment_3 (aid, tid, pid, uid, dateline, filename, filesize, attachment, isimage) VALUES
 (1, 1, 1, 1, 1600001000, '图1.png', 100, '202009/13/abc.png', 1),
 (2, 1, 1, 1, 1600001000, '说明 (1).zip', 200, '202009/13/def.zip', 0);

INSERT INTO pre_forum_memberrecommend (tid, recommenduid, dateline) VALUES (1, 2, 1600001100), (1, 2, 1600001101), (1, 6, 1600001102),
 (7, 3, 1600006200); -- 楼层在分表里的主题
INSERT INTO pre_forum_hotreply_member (tid, pid, uid, attitude) VALUES (1, 2, 1, 1), (1, 2, 3, 0);
