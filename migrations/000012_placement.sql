-- Rules supplied by the business owner on 2026-11-17; see docs/business-rules.md.
ALTER TABLE applications ADD COLUMN academic_year INTEGER NOT NULL DEFAULT 0;
ALTER TABLE applications ADD COLUMN process_open INTEGER NOT NULL DEFAULT 1 CHECK(process_open IN (0,1));
UPDATE applications SET academic_year=CAST(strftime('%Y',created_at,'+5 hours') AS INTEGER)-CASE WHEN CAST(strftime('%m',created_at,'+5 hours') AS INTEGER)<9 THEN 1 ELSE 0 END;
UPDATE applications SET process_open=0 WHERE status='withdrawn';
-- Preserve legacy duplicates as read-only history, with the earliest active record retained.
UPDATE applications SET process_open=0 WHERE id IN (SELECT id FROM (SELECT id,row_number() OVER(PARTITION BY user_id,academic_year ORDER BY created_at,id) n FROM applications WHERE process_open=1) WHERE n>1);
CREATE UNIQUE INDEX application_active_year ON applications(user_id,academic_year) WHERE process_open=1;
INSERT INTO auth_permissions(id,scoped) VALUES ('commission.manage',0),('commission.vote',0),('bookings.own',0),('bookings.manage',1);
INSERT INTO auth_role_permissions VALUES ('administration','commission.manage'),('administration','commission.vote'),('registry_staff','commission.vote'),('commandant','commission.vote'),('student','bookings.own'),('commandant','bookings.manage');
CREATE TABLE commission_members(user_id TEXT PRIMARY KEY REFERENCES auth_users(id),chair INTEGER NOT NULL CHECK(chair IN (0,1)));
CREATE UNIQUE INDEX commission_one_chair ON commission_members(chair) WHERE chair=1;
CREATE TABLE application_rankings(
 id INTEGER PRIMARY KEY,application_id TEXT NOT NULL REFERENCES applications(id),algorithm TEXT NOT NULL,
 academic_year INTEGER NOT NULL,submitted_at TEXT NOT NULL,registration INTEGER NOT NULL,
 position INTEGER NOT NULL CHECK(position>0),explanation TEXT NOT NULL,calculated_at TEXT NOT NULL
);
CREATE TABLE commission_cases(
 id TEXT PRIMARY KEY,application_id TEXT NOT NULL REFERENCES applications(id),content_revision INTEGER NOT NULL,
 ranking_id INTEGER NOT NULL REFERENCES application_rankings(id),chair_id TEXT NOT NULL REFERENCES auth_users(id),
 state TEXT NOT NULL CHECK(state IN ('draft','approved','rejected','revoked','completed')),
 basis TEXT NOT NULL DEFAULT '',out_of_order TEXT NOT NULL DEFAULT '',opened_by TEXT NOT NULL REFERENCES auth_users(id),
 opened_at TEXT NOT NULL,closed_by TEXT REFERENCES auth_users(id),closed_at TEXT NOT NULL DEFAULT '',
 effective_at TEXT NOT NULL DEFAULT '',version INTEGER NOT NULL DEFAULT 1
);
CREATE UNIQUE INDEX commission_current_case ON commission_cases(application_id) WHERE state IN ('draft','approved');
CREATE TABLE commission_case_members(case_id TEXT NOT NULL REFERENCES commission_cases(id),user_id TEXT NOT NULL REFERENCES auth_users(id),PRIMARY KEY(case_id,user_id));
CREATE TABLE commission_votes(case_id TEXT NOT NULL,user_id TEXT NOT NULL,value TEXT NOT NULL CHECK(value IN ('yes','no','abstain')),version INTEGER NOT NULL,occurred_at TEXT NOT NULL,PRIMARY KEY(case_id,user_id),FOREIGN KEY(case_id,user_id) REFERENCES commission_case_members(case_id,user_id));
CREATE TABLE commission_history(id INTEGER PRIMARY KEY,case_id TEXT NOT NULL REFERENCES commission_cases(id),actor_id TEXT NOT NULL REFERENCES auth_users(id),action TEXT NOT NULL,value TEXT NOT NULL DEFAULT '',basis TEXT NOT NULL DEFAULT '',occurred_at TEXT NOT NULL);
CREATE TABLE placement_notifications(id INTEGER PRIMARY KEY,user_id TEXT NOT NULL REFERENCES auth_users(id),application_id TEXT NOT NULL REFERENCES applications(id),kind TEXT NOT NULL,event_key TEXT NOT NULL UNIQUE,created_at TEXT NOT NULL,read_at TEXT NOT NULL DEFAULT '');
CREATE TABLE bookings(
 id TEXT PRIMARY KEY,user_id TEXT NOT NULL REFERENCES auth_users(id),application_id TEXT NOT NULL REFERENCES applications(id),
 bed_id TEXT NOT NULL REFERENCES inventory_beds(id),dormitory_id TEXT NOT NULL REFERENCES inventory_dormitories(id),
 state TEXT NOT NULL CHECK(state IN ('pending','confirmed','cancelled','expired','realized')),
 started_at INTEGER NOT NULL,expires_at INTEGER NOT NULL,warning_at INTEGER NOT NULL,extension_seconds INTEGER NOT NULL CHECK(extension_seconds>0),
 extended INTEGER NOT NULL DEFAULT 0 CHECK(extended IN (0,1)),warned INTEGER NOT NULL DEFAULT 0 CHECK(warned IN (0,1)),
 version INTEGER NOT NULL DEFAULT 1,contract_active INTEGER NOT NULL DEFAULT 0 CHECK(contract_active IN (0,1)),residence_active INTEGER NOT NULL DEFAULT 0 CHECK(residence_active IN (0,1)),
 CHECK(expires_at>started_at AND warning_at<expires_at)
);
CREATE UNIQUE INDEX booking_active_bed ON bookings(bed_id) WHERE state IN ('pending','confirmed','realized');
CREATE UNIQUE INDEX booking_active_student ON bookings(user_id) WHERE state IN ('pending','confirmed','realized');
CREATE TABLE booking_operations(user_id TEXT NOT NULL REFERENCES auth_users(id),operation_key TEXT NOT NULL,booking_id TEXT NOT NULL REFERENCES bookings(id),action TEXT NOT NULL,PRIMARY KEY(user_id,operation_key));
CREATE TABLE booking_history(id INTEGER PRIMARY KEY,booking_id TEXT NOT NULL REFERENCES bookings(id),actor_id TEXT NOT NULL,action TEXT NOT NULL,state TEXT NOT NULL,basis TEXT NOT NULL,occurred_at INTEGER NOT NULL,expires_at INTEGER NOT NULL,version INTEGER NOT NULL,UNIQUE(booking_id,version));
ALTER TABLE inventory_beds ADD COLUMN booking_id TEXT REFERENCES bookings(id);
CREATE TRIGGER inventory_reserved_archive BEFORE UPDATE OF archived ON inventory_beds WHEN NEW.archived=1 AND OLD.status IN ('reserved','occupied') BEGIN SELECT RAISE(ABORT,'cannot archive allocated bed'); END;
CREATE TRIGGER inventory_booking_status BEFORE UPDATE OF status ON inventory_beds WHEN OLD.booking_id IS NOT NULL AND NEW.status NOT IN ('reserved','occupied') AND NEW.booking_id IS NOT NULL BEGIN SELECT RAISE(ABORT,'booking owns bed'); END;
CREATE TRIGGER application_rankings_no_update BEFORE UPDATE ON application_rankings BEGIN SELECT RAISE(ABORT,'immutable history'); END;
CREATE TRIGGER application_rankings_no_delete BEFORE DELETE ON application_rankings BEGIN SELECT RAISE(ABORT,'immutable history'); END;
CREATE TRIGGER commission_case_members_no_update BEFORE UPDATE ON commission_case_members BEGIN SELECT RAISE(ABORT,'immutable history'); END;
CREATE TRIGGER commission_case_members_no_delete BEFORE DELETE ON commission_case_members BEGIN SELECT RAISE(ABORT,'immutable history'); END;
CREATE TRIGGER commission_history_no_update BEFORE UPDATE ON commission_history BEGIN SELECT RAISE(ABORT,'immutable history'); END;
CREATE TRIGGER commission_history_no_delete BEFORE DELETE ON commission_history BEGIN SELECT RAISE(ABORT,'immutable history'); END;
CREATE TRIGGER booking_operations_no_update BEFORE UPDATE ON booking_operations BEGIN SELECT RAISE(ABORT,'immutable history'); END;
CREATE TRIGGER booking_operations_no_delete BEFORE DELETE ON booking_operations BEGIN SELECT RAISE(ABORT,'immutable history'); END;
CREATE TRIGGER booking_history_no_update BEFORE UPDATE ON booking_history BEGIN SELECT RAISE(ABORT,'immutable history'); END;
CREATE TRIGGER booking_history_no_delete BEFORE DELETE ON booking_history BEGIN SELECT RAISE(ABORT,'immutable history'); END;
-- Human authors retain their FK; background work has a separate technical actor.
ALTER TABLE inventory_bed_history RENAME TO inventory_bed_history_legacy;
CREATE TABLE inventory_bed_history (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 bed_id TEXT NOT NULL REFERENCES inventory_beds(id) ON DELETE RESTRICT ON UPDATE RESTRICT,
 version INTEGER NOT NULL CHECK(version>0),
 action TEXT NOT NULL CHECK(action IN ('created','updated','archived','restored','status_changed')),
 old_status TEXT CHECK(old_status IN ('free','reserved','occupied','maintenance','unavailable')),
 new_status TEXT NOT NULL CHECK(new_status IN ('free','reserved','occupied','maintenance','unavailable')),
 basis TEXT NOT NULL CHECK(length(trim(basis)) BETWEEN 1 AND 1000),
 actor_id TEXT REFERENCES auth_users(id) ON DELETE RESTRICT ON UPDATE RESTRICT,
 system_actor TEXT NOT NULL DEFAULT '',
 occurred_at TEXT NOT NULL,
 UNIQUE(bed_id,version),
 CHECK((actor_id IS NOT NULL AND system_actor='') OR (actor_id IS NULL AND system_actor='system:bookings')),
 CHECK((action='created' AND old_status IS NULL AND new_status='free' AND version=1) OR (action<>'created' AND old_status IS NOT NULL))
);
INSERT INTO inventory_bed_history(id,bed_id,version,action,old_status,new_status,basis,actor_id,occurred_at)
 SELECT id,bed_id,version,action,old_status,new_status,basis,actor_id,occurred_at FROM inventory_bed_history_legacy;
DROP TABLE inventory_bed_history_legacy;
CREATE TABLE application_create_operations(
 user_id TEXT NOT NULL REFERENCES auth_users(id),operation_key TEXT NOT NULL,
 application_id TEXT NOT NULL REFERENCES applications(id),PRIMARY KEY(user_id,operation_key)
);
CREATE TRIGGER application_create_operations_no_update BEFORE UPDATE ON application_create_operations BEGIN SELECT RAISE(ABORT,'immutable operation'); END;
CREATE TRIGGER application_create_operations_no_delete BEFORE DELETE ON application_create_operations BEGIN SELECT RAISE(ABORT,'immutable operation'); END;
