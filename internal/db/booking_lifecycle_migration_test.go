package db

import (
	"github.com/pressly/goose/v3"
	"strings"
	"testing"
)

func TestBookingLifecycleMigrationPreservesMeetingsAndCustomCopy(t *testing.T) {
	database, err := Open("sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	goose.SetBaseFS(migrations)
	if err = goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err = goose.UpTo(database, "migrations", 107); err != nil {
		t.Fatal(err)
	}
	_, err = database.Exec(`INSERT INTO users(id,email,name)VALUES('u','u@example.test','User');
 INSERT INTO event_types(id,user_id,slug,name,duration_minutes,msg_cancellation,html_cancellation)VALUES('et','u','meeting','Meeting',30,'Original prefix. We will send a fresh, one-time scheduling link shortly. Original footer.','<p>We will send a fresh, one-time scheduling link shortly.</p>');
 INSERT INTO event_types(id,user_id,slug,name,duration_minutes,msg_cancellation)VALUES('other','u','other','Other',30,'Keep this custom cancellation.');
 INSERT INTO bookings(id,event_type_id,host_id,start_at,end_at,status,external_event_id)VALUES('bk','et','u','2099-01-01T10:00:00Z','2099-01-01T10:30:00Z','confirmed','original-event');
 INSERT INTO booking_hosts(id,booking_id,user_id,is_primary,external_event_id)VALUES('seat','bk','u',1,'original-event')`)
	if err != nil {
		t.Fatal(err)
	}
	if err = Migrate(database); err != nil {
		t.Fatal(err)
	}
	var layout, event, plain, html, other string
	if err = database.QueryRow(`SELECT b.calendar_layout,b.external_event_id,et.msg_cancellation,et.html_cancellation FROM bookings b JOIN event_types et ON et.id=b.event_type_id WHERE b.id='bk'`).Scan(&layout, &event, &plain, &html); err != nil {
		t.Fatal(err)
	}
	if layout != "legacy" || event != "original-event" {
		t.Fatal("existing invitation layout changed", layout, event)
	}
	if !strings.HasPrefix(plain, "Original prefix.") || !strings.HasSuffix(plain, "Original footer.") || !strings.Contains(plain, "{HostEmail}") || !strings.Contains(html, `mailto:{HostEmail}`) || strings.Contains(plain, "shortly") {
		t.Fatal("targeted cancellation correction failed", plain, html)
	}
	if err = database.QueryRow(`SELECT msg_cancellation FROM event_types WHERE id='other'`).Scan(&other); err != nil || other != "Keep this custom cancellation." {
		t.Fatal("unrelated custom copy changed", other, err)
	}
	if err = goose.DownTo(database, "migrations", 107); err != nil {
		t.Fatal(err)
	}
	if err = Migrate(database); err != nil {
		t.Fatal(err)
	}
}
