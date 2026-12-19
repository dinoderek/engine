-- A control database written by the server from before review records, timelines and the run archive:
-- a merged task, a running task whose attempt asked and was answered, and a waiting task.
-- Its merged PR's number is {pr}, which the test fills in.
PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE items (
 id TEXT PRIMARY KEY, kind TEXT NOT NULL, repo TEXT NOT NULL DEFAULT '', plan TEXT NOT NULL DEFAULT '',
 state TEXT NOT NULL DEFAULT '', coordinating INTEGER NOT NULL DEFAULT 0, attempt TEXT NOT NULL DEFAULT '',
 slug TEXT NOT NULL DEFAULT '', version INTEGER NOT NULL DEFAULT 0, data TEXT NOT NULL);
INSERT INTO items VALUES('r1','repo','','','active',0,'','owner/app',1,'{"id":"r1","kind":"repo","version":1,"title":"App","slug":"owner/app","remote":"ssh://example.test/app","state":"active"}');
INSERT INTO items VALUES('t5','task','r1','p2','todo',0,'','',1,'{"id":"t5","kind":"task","version":1,"repo":"r1","plan":"p2","title":"Waiting before review records","body":"## Outcome\n\nWaiting before review records.\n","state":"todo"}');
INSERT INTO items VALUES('p2','plan','r1','','planned',1,'','',4,'{"id":"p2","kind":"plan","version":4,"repo":"r1","title":"Before review records","body":"## Outcome\n\nShipped before review records.\n","state":"planned","coordinating":true,"approved_version":1,"delivery":"task"}');
INSERT INTO items VALUES('t3','task','r1','p2','done',0,'a6','',4,'{"id":"t3","kind":"task","version":4,"repo":"r1","plan":"p2","title":"Merged before review records","body":"## Outcome\n\nMerged before review records.\n","state":"done","pr":"https://github.com/owner/app/pull/{pr}","attempt":"a6"}');
INSERT INTO items VALUES('t4','task','r1','p2','running',0,'a7','',4,'{"id":"t4","kind":"task","version":4,"repo":"r1","plan":"p2","title":"Running before review records","body":"## Outcome\n\nRunning before review records.\n","state":"running","attempt":"a7"}');
CREATE TABLE item_deps (item TEXT NOT NULL, depends TEXT NOT NULL, PRIMARY KEY(item, depends)) WITHOUT ROWID;
CREATE TABLE item_requires (item TEXT NOT NULL, cap TEXT NOT NULL, PRIMARY KEY(item, cap)) WITHOUT ROWID;
CREATE TABLE attempts (
 id TEXT PRIMARY KEY, item TEXT NOT NULL, state TEXT NOT NULL, host TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
INSERT INTO attempts VALUES('a6','t3','ended','devbox','{"id":"a6","item":"t3","host":"devbox","harness":"claude","run_id":"app-3-a6","state":"ended","window":"@1","started":"2026-12-10T09:00:00Z","ended":"2026-12-10T09:42:00Z","waiting_since":"0001-01-01T00:00:00Z","notice":"0001-01-01T00:00:00Z","resume_at":"0001-01-01T00:00:00Z"}');
INSERT INTO attempts VALUES('a7','t4','running','devbox','{"id":"a7","item":"t4","host":"devbox","harness":"claude","run_id":"app-4-a7","state":"running","window":"@2","started":"2026-12-10T09:42:00Z","ended":"0001-01-01T00:00:00Z","waiting_since":"0001-01-01T00:00:00Z","notice":"0001-01-01T00:00:00Z","resume_at":"0001-01-01T00:00:00Z"}');
CREATE TABLE updates (
 id INTEGER PRIMARY KEY, item TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL, author TEXT NOT NULL DEFAULT '',
 reply_to INTEGER NOT NULL DEFAULT 0, recipient TEXT NOT NULL DEFAULT '', task TEXT NOT NULL DEFAULT '',
 requires_reply INTEGER NOT NULL DEFAULT 0, data TEXT NOT NULL);
INSERT INTO updates VALUES(1,'r1','created','operator',0,'','',0,'{"id":1,"item":"r1","author":"operator","at":"2026-12-10T09:00:00Z","kind":"created","body":"App","snapshot":{"id":"r1","kind":"repo","version":1,"title":"App","state":"active"}}');
INSERT INTO updates VALUES(2,'p2','created','operator',0,'','',0,'{"id":2,"item":"p2","author":"operator","at":"2026-12-10T09:00:00Z","kind":"created","body":"Before review records","snapshot":{"id":"p2","kind":"plan","version":1,"title":"Before review records","state":"prepare"}}');
INSERT INTO updates VALUES(3,'t3','created','operator',0,'','',0,'{"id":3,"item":"t3","author":"operator","at":"2026-12-10T09:00:00Z","kind":"created","body":"Merged before review records","snapshot":{"id":"t3","kind":"task","version":1,"title":"Merged before review records","state":"todo"}}');
INSERT INTO updates VALUES(4,'t4','created','operator',0,'','',0,'{"id":4,"item":"t4","author":"operator","at":"2026-12-10T09:00:00Z","kind":"created","body":"Running before review records","snapshot":{"id":"t4","kind":"task","version":1,"title":"Running before review records","state":"todo"}}');
INSERT INTO updates VALUES(5,'t5','created','operator',0,'','',0,'{"id":5,"item":"t5","author":"operator","at":"2026-12-10T09:00:00Z","kind":"created","body":"Waiting before review records","snapshot":{"id":"t5","kind":"task","version":1,"title":"Waiting before review records","state":"todo"}}');
INSERT INTO updates VALUES(6,'p2','approve','operator',0,'','',0,'{"id":6,"item":"p2","author":"operator","at":"2026-12-10T09:00:00Z","kind":"approve","body":"approved (version 2)","snapshot":{"id":"p2","kind":"plan","version":2,"title":"Before review records","state":"approved"}}');
INSERT INTO updates VALUES(7,'p2','state','operator',0,'','',0,'{"id":7,"item":"p2","author":"operator","at":"2026-12-10T09:00:00Z","kind":"state","body":"planned (version 3)","snapshot":{"id":"p2","kind":"plan","version":3,"title":"Before review records","state":"planned"}}');
INSERT INTO updates VALUES(8,'p2','run','operator',0,'','',0,'{"id":8,"item":"p2","author":"operator","at":"2026-12-10T09:00:00Z","kind":"run","body":"planned (version 4)","snapshot":{"id":"p2","kind":"plan","version":4,"title":"Before review records","state":"planned"}}');
INSERT INTO updates VALUES(9,'t3','dispatch','operator',0,'','',0,'{"id":9,"item":"t3","author":"operator","at":"2026-12-10T09:00:00Z","kind":"dispatch","body":"a6 on devbox, claude","snapshot":{"id":"t3","kind":"task","version":2,"title":"Merged before review records","state":"running"}}');
INSERT INTO updates VALUES(10,'t3','execution','coordinator',0,'','',0,'{"id":10,"item":"t3","author":"coordinator","at":"2026-12-10T09:00:00Z","kind":"execution","body":"a6: running","snapshot":{"id":"t3","kind":"task","version":2,"title":"Merged before review records","state":"running"}}');
INSERT INTO updates VALUES(11,'t3','say','a6',0,'','',0,'{"id":11,"item":"t3","author":"a6","at":"2026-12-10T09:05:00Z","kind":"say","body":"Started.","snapshot":{"id":"t3","kind":"task","version":2,"title":"Merged before review records","state":"running"}}');
INSERT INTO updates VALUES(12,'t3','state','a6',0,'','',0,'{"id":12,"item":"t3","author":"a6","at":"2026-12-10T09:35:00Z","kind":"state","body":"in-review (version 3)","snapshot":{"id":"t3","kind":"task","version":3,"title":"Merged before review records","state":"in-review"}}');
INSERT INTO updates VALUES(13,'t3','merge-request','a6',0,'','',0,'{"id":13,"item":"t3","author":"a6","at":"2026-12-10T09:35:00Z","kind":"merge-request","body":"Ready to merge https://github.com/owner/app/pull/{pr} at aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa (squash); review APPROVED.","snapshot":{"id":"t3","kind":"task","version":3,"title":"Merged before review records","state":"in-review"},"merge":{"pr":"https://github.com/owner/app/pull/{pr}","head":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","method":"squash","verdict":"APPROVED"}}');
INSERT INTO updates VALUES(14,'t3','merged','coordinator',13,'','',0,'{"id":14,"item":"t3","author":"coordinator","at":"2026-12-10T09:40:00Z","kind":"merged","body":"Merged https://github.com/owner/app/pull/{pr}.","reply_to":13,"snapshot":{"id":"t3","kind":"task","version":4,"title":"Merged before review records","state":"done"}}');
INSERT INTO updates VALUES(15,'t3','say','coordinator',13,'operator','',0,'{"id":15,"item":"t3","author":"coordinator","at":"2026-12-10T09:40:00Z","kind":"say","body":"https://github.com/owner/app/pull/{pr} merged while its merge queue entry was changing; the task is done. Check that the merged commit is the one you expect.\n\nMerged https://github.com/owner/app/pull/{pr}.","recipient":"operator","reply_to":13,"snapshot":{"id":"t3","kind":"task","version":4,"title":"Merged before review records","state":"done"},"lead":"https://github.com/owner/app/pull/{pr} merged while its merge queue entry was changing; the task is done. Check that the merged commit is the one you expect.","detail":"Merged https://github.com/owner/app/pull/{pr}.","notice":"generic"}');
INSERT INTO updates VALUES(16,'t3','execution','coordinator',0,'','',0,'{"id":16,"item":"t3","author":"coordinator","at":"2026-12-10T09:42:00Z","kind":"execution","body":"a6: ended","snapshot":{"id":"t3","kind":"task","version":4,"title":"Merged before review records","state":"done"}}');
INSERT INTO updates VALUES(17,'t4','dispatch','operator',0,'','',0,'{"id":17,"item":"t4","author":"operator","at":"2026-12-10T09:42:00Z","kind":"dispatch","body":"a7 on devbox, claude","snapshot":{"id":"t4","kind":"task","version":2,"title":"Running before review records","state":"running"}}');
INSERT INTO updates VALUES(18,'t4','execution','coordinator',0,'','',0,'{"id":18,"item":"t4","author":"coordinator","at":"2026-12-10T09:42:00Z","kind":"execution","body":"a7: running","snapshot":{"id":"t4","kind":"task","version":2,"title":"Running before review records","state":"running"}}');
INSERT INTO updates VALUES(19,'t4','say','a7',0,'','',0,'{"id":19,"item":"t4","author":"a7","at":"2026-12-10T09:45:00Z","kind":"say","body":"Started.","snapshot":{"id":"t4","kind":"task","version":2,"title":"Running before review records","state":"running"}}');
INSERT INTO updates VALUES(20,'t4','ask','a7',0,'operator','',1,'{"id":20,"item":"t4","author":"a7","at":"2026-12-10T09:45:00Z","kind":"ask","body":"Keep the old flag?","recipient":"operator","requires_reply":true,"snapshot":{"id":"t4","kind":"task","version":3,"title":"Running before review records","state":"needs-human"}}');
INSERT INTO updates VALUES(21,'t4','resolved','operator',20,'','',0,'{"id":21,"item":"t4","author":"operator","at":"2026-12-10T09:49:00Z","kind":"resolved","body":"Keep it.","reply_to":20,"snapshot":{"id":"t4","kind":"task","version":3,"title":"Running before review records","state":"needs-human"}}');
INSERT INTO updates VALUES(22,'t4','state','operator',0,'','',0,'{"id":22,"item":"t4","author":"operator","at":"2026-12-10T09:49:00Z","kind":"state","body":"running (version 4)","snapshot":{"id":"t4","kind":"task","version":4,"title":"Running before review records","state":"running"}}');
CREATE TABLE queue (task TEXT PRIMARY KEY, repo TEXT NOT NULL, seq INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE credentials (hash TEXT PRIMARY KEY, attempt TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
INSERT INTO credentials VALUES('e745eb9e73ebcbd6a8540bc2e3b3d297cc74f84d87198bd742cca25aded0dcc1','a6','{"name":"a6","role":"worker","attempt":"a6"}');
INSERT INTO credentials VALUES('dcec86d94ea8a556ba99a259ee4bf46b387ebe1b5893d849c43d58fe5b4166eb','a7','{"name":"a7","role":"worker","attempt":"a7"}');
CREATE TABLE receipts (
 key TEXT PRIMARY KEY, created TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
 attempt TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
INSERT INTO receipts VALUES('e467e57d964428bf5b6ab7e9b090d402a64fe59b017ce2e335e914b5a778a29e','2026-12-10T09:00:00.000Z','','{"digest":"c2dce627da8f6556743611b806834148574f8f656813f7e3f9df6ec6242b3f14","response":{"item":{"id":"r1","kind":"repo","version":1,"title":"App","slug":"owner/app","remote":"ssh://example.test/app","state":"active"}}}');
INSERT INTO receipts VALUES('3f4bc240b37178adc64cb737d9369f204e6a72da778a62315bda642a3ac19004','2026-12-10T09:00:00.000Z','','{"digest":"403ef2c7f5be536fda73a347f97c9116bdb32b34383e89cf9d3d4ad6e23b5b37","response":{"item":{"id":"p2","kind":"plan","version":1,"repo":"r1","title":"Before review records","body":"## Outcome\n\nShipped before review records.\n","state":"prepare","delivery":"task"}}}');
INSERT INTO receipts VALUES('4da8a41820e19d1465bcce5c83505d7f21cca6846bee6741ce5e3193547a1ae1','2026-12-10T09:00:00.000Z','','{"digest":"cbff095f11e41042e32174494f0c8a0d6d62bcd1b4d6b424e201aa17ca44463f","response":{"item":{"id":"t3","kind":"task","version":1,"repo":"r1","plan":"p2","title":"Merged before review records","body":"## Outcome\n\nMerged before review records.\n","state":"todo"}}}');
INSERT INTO receipts VALUES('8afda7404eda8ad90f9ff8a3997627e23f98295a8139c46e3f587afb8fe29c3d','2026-12-10T09:00:00.000Z','','{"digest":"2275b21514b6f73ea3625f6daeb6d0de5420b082a799d259c871361d7688a68f","response":{"item":{"id":"t4","kind":"task","version":1,"repo":"r1","plan":"p2","title":"Running before review records","body":"## Outcome\n\nRunning before review records.\n","state":"todo"}}}');
INSERT INTO receipts VALUES('3d24f8d85c91d17cbec8e4f39f5ca7c5bc42be850203853a3b49833513d8f2a9','2026-12-10T09:00:00.000Z','','{"digest":"26fe04fea204faf7e64c09da47540c58f664dbddad2c738a485975c2ded94fee","response":{"item":{"id":"t5","kind":"task","version":1,"repo":"r1","plan":"p2","title":"Waiting before review records","body":"## Outcome\n\nWaiting before review records.\n","state":"todo"}}}');
INSERT INTO receipts VALUES('fa8ce2c8406a6667366fa5109f326daa044985b80cb085c19f476eb9a076c218','2026-12-10T09:00:00.000Z','','{"digest":"6a0baa08f37df80a20eca514744a0384277a484dac2899dc6aa86b9138395b42","response":{"item":{"id":"p2","kind":"plan","version":2,"repo":"r1","title":"Before review records","body":"## Outcome\n\nShipped before review records.\n","state":"approved","approved_version":1,"delivery":"task"}}}');
INSERT INTO receipts VALUES('330a7ce95cc9dc429e76da0ce6d462da3ea34e45afc1f7be41ec914566423ec6','2026-12-10T09:00:00.000Z','','{"digest":"5597049cb2248cb3b0d176d6d1ac8524431d432c8f6b3a24a5eb1f9eb83aec5d","response":{"item":{"id":"p2","kind":"plan","version":3,"repo":"r1","title":"Before review records","body":"## Outcome\n\nShipped before review records.\n","state":"planned","approved_version":1,"delivery":"task"}}}');
INSERT INTO receipts VALUES('70b654a19d0e012de5e0b5f97169c8a5df5943d3b6471e37b022a8fc0a5a9d70','2026-12-10T09:00:00.000Z','','{"digest":"b18d723b51c6f6200327fee90a3b404191b07070348e64d0f522b82d7c8ef774","response":{"item":{"id":"p2","kind":"plan","version":4,"repo":"r1","title":"Before review records","body":"## Outcome\n\nShipped before review records.\n","state":"planned","coordinating":true,"approved_version":1,"delivery":"task"}}}');
INSERT INTO receipts VALUES('73d542e4cc66da69fa4b79d9b77bb98883bb38c3216dc66222b78f0825231a33','2026-12-10T09:00:00.000Z','a6','{"digest":"6c5dda571ec8371a2cb810afb59bcd524e5d43dcff27e80d0fef313a62badfc3","response":{"item":{"id":"t3","kind":"task","version":2,"repo":"r1","plan":"p2","title":"Merged before review records","body":"## Outcome\n\nMerged before review records.\n","state":"running","attempt":"a6"},"attempt":{"id":"a6","item":"t3","host":"devbox","harness":"claude","run_id":"app-3-a6","state":"dispatching","started":"2026-12-10T09:00:00Z","ended":"0001-01-01T00:00:00Z","waiting_since":"0001-01-01T00:00:00Z","notice":"0001-01-01T00:00:00Z","resume_at":"0001-01-01T00:00:00Z"},"credential":"74dc8b2938c9f007c1560b9d2f2c3f1d3d86ed75482d2e16aad6002463bf5073"}}');
INSERT INTO receipts VALUES('b1a3928238cdb08007848ff8406bcfd5c16a2a7dfac5032443a724eff0e8cfc4','2026-12-10T09:05:00.000Z','','{"digest":"070b82d93bb03821d8cee068410d956fa6493dc699bbbf88c194a8dd83ee0696","response":{"updates":[{"id":11,"item":"t3","author":"a6","at":"2026-12-10T09:05:00Z","kind":"say","body":"Started.","snapshot":{"id":"t3","kind":"task","version":2,"title":"Merged before review records","state":"running"}}]}}');
INSERT INTO receipts VALUES('71f7009edcdd4fbaf55bb4c113ab436f305766f2ceb78c27e6acec812aa3c42b','2026-12-10T09:35:00.000Z','','{"digest":"c77f1b13eae13b2da42b41455e5ea9eefd2a67f5d250eb45a3e1e018efd3ac03","response":{"item":{"id":"t3","kind":"task","version":3,"repo":"r1","plan":"p2","title":"Merged before review records","body":"## Outcome\n\nMerged before review records.\n","state":"in-review","pr":"https://github.com/owner/app/pull/{pr}","attempt":"a6"}}}');
INSERT INTO receipts VALUES('7141e4e02a168e6d8138aa2b23dc0ff7b5449fa61cf9b90cfac6b17cde20068b','2026-12-10T09:35:00.000Z','','{"digest":"a82901fc9f6c24c6878e895c201cf12349d27d74322930fb269d62dcb4be217f","response":{"updates":[{"id":13,"item":"t3","author":"a6","at":"2026-12-10T09:35:00Z","kind":"merge-request","body":"Ready to merge https://github.com/owner/app/pull/{pr} at aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa (squash); review APPROVED.","snapshot":{"id":"t3","kind":"task","version":3,"title":"Merged before review records","state":"in-review"},"merge":{"pr":"https://github.com/owner/app/pull/{pr}","head":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","method":"squash","verdict":"APPROVED"}}],"queue":[{"task":"t3","repo":"r1","request":13,"pr":"https://github.com/owner/app/pull/{pr}","head":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","seq":13,"phase":"queued"}]}}');
INSERT INTO receipts VALUES('bdb70782e9f537147443938641d4b839151b6d4944c621ba9ed0e28be3d71a55','2026-12-10T09:42:00.000Z','a7','{"digest":"c2f629fb7f55c1f631719fcee02f82d44d6f0da682ca8eb981aa5f605843e7c2","response":{"item":{"id":"t4","kind":"task","version":2,"repo":"r1","plan":"p2","title":"Running before review records","body":"## Outcome\n\nRunning before review records.\n","state":"running","attempt":"a7"},"attempt":{"id":"a7","item":"t4","host":"devbox","harness":"claude","run_id":"app-4-a7","state":"dispatching","started":"2026-12-10T09:42:00Z","ended":"0001-01-01T00:00:00Z","waiting_since":"0001-01-01T00:00:00Z","notice":"0001-01-01T00:00:00Z","resume_at":"0001-01-01T00:00:00Z"},"credential":"a3b4518d99cbd514cf5d0ea0a9a4bfa77600696df6ebdcbbcd427547522344c4"}}');
INSERT INTO receipts VALUES('6c01ef82f904dd72d05824b12f31f2ffab27272de71c1978ef879ff78e800fd0','2026-12-10T09:45:00.000Z','','{"digest":"fd4a1f537128af1b9e30d88980b82668a3c1ba2914e9a0050b5a06de9934892a","response":{"updates":[{"id":19,"item":"t4","author":"a7","at":"2026-12-10T09:45:00Z","kind":"say","body":"Started.","snapshot":{"id":"t4","kind":"task","version":2,"title":"Running before review records","state":"running"}}]}}');
INSERT INTO receipts VALUES('d1b64602707622c58ce4db64ebee7b7b6a3b500a0340830afd340f3dac9b8611','2026-12-10T09:45:00.000Z','','{"digest":"d8df3ed566d8e6185455227160344ca5d86fdee73f6a034f411fa8f5e05eb2ef","response":{"updates":[{"id":20,"item":"t4","author":"a7","at":"2026-12-10T09:45:00Z","kind":"ask","body":"Keep the old flag?","recipient":"operator","requires_reply":true,"snapshot":{"id":"t4","kind":"task","version":3,"title":"Running before review records","state":"needs-human"}}]}}');
INSERT INTO receipts VALUES('43112410981662d4ef4aa9db68d5833c647eb1eae2b6efbdf481904a82c5bae6','2026-12-10T09:49:00.000Z','','{"digest":"e88c395f73bd2f8eb99dd0c03db5212be31231cb9c6521f6ab51247b8004078b","response":{"updates":[{"id":21,"item":"t4","author":"operator","at":"2026-12-10T09:49:00Z","kind":"resolved","body":"Keep it.","reply_to":20,"snapshot":{"id":"t4","kind":"task","version":3,"title":"Running before review records","state":"needs-human"}},{"id":22,"item":"t4","author":"operator","at":"2026-12-10T09:49:00Z","kind":"state","body":"running (version 4)","snapshot":{"id":"t4","kind":"task","version":4,"title":"Running before review records","state":"running"}}]}}');
CREATE TABLE hosts (name TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE counters (name TEXT PRIMARY KEY, value INTEGER NOT NULL);
INSERT INTO counters VALUES('next',8);
CREATE TABLE marks (name TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE incidents (
 id TEXT PRIMARY KEY, class TEXT NOT NULL, cause TEXT NOT NULL, target TEXT NOT NULL DEFAULT '',
 host TEXT NOT NULL DEFAULT '', generation TEXT NOT NULL DEFAULT '', parent TEXT NOT NULL DEFAULT '',
 state TEXT NOT NULL, acting TEXT NOT NULL DEFAULT '', acting_host TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
CREATE TABLE recovery_budgets (
 class TEXT NOT NULL, subject TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(class, subject)) WITHOUT ROWID;
CREATE TABLE telegram_deliveries (
 update_id INTEGER PRIMARY KEY, message_id INTEGER NOT NULL DEFAULT 0,
 text TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '', settled INTEGER NOT NULL DEFAULT 0);
CREATE TABLE telegram_state (
 id INTEGER PRIMARY KEY CHECK(id=1), offset INTEGER NOT NULL DEFAULT 0,
 digest_at TEXT NOT NULL DEFAULT '');
INSERT INTO telegram_state VALUES(1,0,'');
CREATE INDEX items_kind ON items(kind, slug);
CREATE INDEX items_repo ON items(repo);
CREATE INDEX items_plan ON items(plan);
CREATE INDEX items_state ON items(state);
CREATE INDEX items_coordinating ON items(coordinating);
CREATE INDEX items_attempt ON items(attempt);
CREATE INDEX item_deps_depends ON item_deps(depends);
CREATE INDEX attempts_item ON attempts(item);
CREATE INDEX attempts_state ON attempts(state);
CREATE INDEX attempts_host ON attempts(host);
CREATE INDEX updates_item ON updates(item, id);
CREATE INDEX updates_task ON updates(task, id);
CREATE INDEX updates_reply ON updates(reply_to, kind);
CREATE INDEX updates_recipient ON updates(recipient, id);
CREATE INDEX updates_author ON updates(author);
CREATE INDEX queue_repo ON queue(repo, seq);
CREATE INDEX credentials_attempt ON credentials(attempt);
CREATE INDEX receipts_created ON receipts(created);
CREATE INDEX receipts_attempt ON receipts(attempt);
CREATE INDEX attempts_limited ON attempts(host) WHERE json_extract(data, '$.limited')=1;
CREATE INDEX updates_asked_item ON updates(item, id) WHERE requires_reply=1;
CREATE INDEX updates_asked_task ON updates(task, id) WHERE requires_reply=1;
CREATE INDEX items_waiting ON items(id) WHERE CASE WHEN json_valid(data) THEN json_extract(data, '$.after') END IS NOT NULL;
CREATE UNIQUE INDEX incidents_open ON incidents(class, cause, target, host, generation) WHERE state<>'closed';
CREATE INDEX incidents_state ON incidents(state);
CREATE INDEX incidents_closed ON incidents(state, julianday(json_extract(data,'$.closed'))) WHERE state='closed';
CREATE INDEX incidents_parent ON incidents(parent);
CREATE INDEX incidents_generation ON incidents(generation, class);
CREATE UNIQUE INDEX incidents_acting ON incidents(acting) WHERE acting<>'';
CREATE INDEX incidents_acting_host ON incidents(acting_host) WHERE acting_host<>'';
COMMIT;
PRAGMA user_version=7;
