package mailer

import (
	"context"
	"errors"
	"github.com/calnode/calnode/internal/db"
	"testing"
)

func TestBookingNoticeReplayAndUncertainSend(t *testing.T) {
	d, err := db.Open("sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err = db.Migrate(d); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO users(id,email,name)VALUES('h','host@example.test','Host')`, `INSERT INTO event_types(id,user_id,slug,name,duration_minutes)VALUES('e','h','test','Test',30)`, `INSERT INTO bookings(id,event_type_id,host_id,start_at,end_at,status)VALUES('b','e','h','2027-01-04T10:00:00Z','2027-01-04T10:30:00Z','confirmed')`} {
		if _, err = d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	sent := 0
	send := func() error { sent++; return nil }
	for i := 0; i < 3; i++ {
		if err = SendBookingOnce(context.Background(), d, "b", "recipient-one", send); err != nil {
			t.Fatal(err)
		}
	}
	if sent != 1 {
		t.Fatal("successful recipient was sent again", sent)
	}
	uncertain := 0
	fail := func() error { uncertain++; return errors.New("response lost") }
	for i := 0; i < 3; i++ {
		if err = SendBookingOnce(context.Background(), d, "b", "recipient-two", fail); err == nil {
			t.Fatal("uncertain send was marked delivered")
		}
	}
	if uncertain != 1 {
		t.Fatal("ambiguous SMTP send was replayed", uncertain)
	}
	if err = SendBookingOnce(context.Background(), d, "b", "next-version", send); err != nil || sent != 2 {
		t.Fatal("new version was suppressed", err)
	}
}
