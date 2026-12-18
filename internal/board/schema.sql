CREATE TABLE limits (
  agent TEXT PRIMARY KEY,
  capacity INTEGER NOT NULL CHECK(capacity BETWEEN 1 AND 20)
);
INSERT INTO limits VALUES ('total',20), ('codex',20), ('agy',20), ('claude',20);

CREATE TABLE tasks (
  id TEXT PRIMARY KEY,
  group_id TEXT NOT NULL DEFAULT '',
  creator TEXT NOT NULL,
  source TEXT NOT NULL,
  agent TEXT NOT NULL,
  title TEXT NOT NULL,
  cwd TEXT NOT NULL,
  reserved INTEGER NOT NULL DEFAULT 0,
  managed INTEGER NOT NULL DEFAULT 0,
  writable INTEGER NOT NULL,
  launch_mode TEXT NOT NULL DEFAULT '',
  priority INTEGER NOT NULL,
  spec TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('held','queued','running','canceling','completed','failed','canceled','interrupted','blocked')),
  attempt INTEGER NOT NULL DEFAULT 0,
  remote TEXT NOT NULL DEFAULT '',
  delivery TEXT NOT NULL DEFAULT '',
  output TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL,
  updated INTEGER NOT NULL
);
CREATE INDEX queue ON tasks(priority DESC, created) WHERE state='queued';
CREATE INDEX active ON tasks(agent,cwd) WHERE state IN ('running','canceling');
CREATE INDEX recent ON tasks(created DESC);
CREATE INDEX by_group ON tasks(group_id,created);
CREATE INDEX by_creator ON tasks(creator,created DESC);
CREATE TABLE deps (
  task TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  parent TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  PRIMARY KEY (task,parent)
);
CREATE INDEX downstream ON deps(parent);
CREATE TABLE messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  sender TEXT NOT NULL,
  source TEXT NOT NULL,
  recipient TEXT NOT NULL,
  target TEXT NOT NULL,
  body TEXT NOT NULL,
  task TEXT NOT NULL DEFAULT '',
  reply INTEGER NOT NULL DEFAULT 0,
  created INTEGER NOT NULL,
  seen INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX unread ON messages(recipient,seen,id);
CREATE TABLE events (
  seq INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  agent TEXT NOT NULL,
  ref TEXT NOT NULL,
  detail TEXT NOT NULL,
  created INTEGER NOT NULL
);
CREATE TABLE sessions (
  id TEXT PRIMARY KEY,
  agent TEXT NOT NULL,
  name TEXT NOT NULL,
  cwd TEXT NOT NULL,
  updated INTEGER NOT NULL
);
CREATE TABLE lease (
  id INTEGER PRIMARY KEY CHECK(id=1),
  owner TEXT NOT NULL,
  term INTEGER NOT NULL,
  expires INTEGER NOT NULL
);
INSERT INTO lease VALUES (1,'',0,0);

CREATE TRIGGER enqueued AFTER INSERT ON tasks BEGIN
  INSERT INTO events(kind,agent,ref,detail,created) VALUES('task',new.agent,new.id,new.state,new.created);
END;
CREATE TRIGGER transitioned AFTER UPDATE OF state ON tasks WHEN old.state<>new.state BEGIN
  INSERT INTO events(kind,agent,ref,detail,created) VALUES('task',new.agent,new.id,new.state,new.updated);
  INSERT INTO messages(sender,source,recipient,target,body,task,created)
    SELECT new.agent,'',new.creator,new.source,'',new.id,new.updated
    WHERE new.state IN ('completed','failed','canceled','interrupted','blocked');
END;
CREATE TRIGGER sent AFTER INSERT ON messages BEGIN
  INSERT INTO events(kind,agent,ref,detail,created) VALUES('message',new.recipient,new.id,new.sender,new.created);
END;
PRAGMA user_version=1;
CREATE INDEX on_managed ON tasks(managed) WHERE managed=1;
CREATE INDEX on_incomplete ON tasks(state) WHERE state IN ('held','queued','running','canceling');
CREATE INDEX by_updated ON tasks(updated DESC);
CREATE INDEX by_task ON messages(task);
CREATE TRIGGER task_purged AFTER DELETE ON tasks BEGIN
 DELETE FROM messages WHERE task=old.id;
END;
CREATE TABLE maintenance (seq INTEGER NOT NULL, stamp INTEGER NOT NULL);
INSERT INTO maintenance VALUES(0,0);

CREATE TRIGGER never_checked_out AFTER UPDATE OF state ON tasks
 WHEN new.managed=1 AND new.attempt=0 AND new.state IN ('blocked','canceled')
 BEGIN UPDATE tasks SET managed=0 WHERE id=new.id; END;
