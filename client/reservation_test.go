package client_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gringolito/terraform-provider-kea/client"
)

const (
	getRequest = `{"command": "reservation-get", "arguments": {"subnet-id": 1, "identifier-type": "hw-address",
		"identifier": "aa:bb:cc:dd:ee:ff", "operation-target": "memory"}}`
	delRequest = `{"command": "reservation-del", "arguments": {"subnet-id": 1, "identifier-type": "hw-address",
		"identifier": "aa:bb:cc:dd:ee:ff", "operation-target": "memory"}}`
	writeRequest = `{"command": "config-write"}`

	// found is a reservation with settings the client doesn't manage.
	found = `[{"result": 0, "text": "Host found.", "arguments": {"subnet-id": 1,
		"hw-address": "aa:bb:cc:dd:ee:ff", "ip-address": "10.0.0.10", "hostname": "old",
		"next-server": "10.0.0.2", "user-context": {"owner": "ops"}}}]`
	restoreRequest = `{"command": "reservation-add", "arguments": {"operation-target": "memory",
		"reservation": {"subnet-id": 1, "hw-address": "aa:bb:cc:dd:ee:ff", "ip-address": "10.0.0.10",
		"hostname": "old", "next-server": "10.0.0.2", "user-context": {"owner": "ops"}}}}`
	notFound = `[{"result": 3, "text": "Host not found."}]`
)

var key = client.ReservationKey{SubnetID: 1, HWAddress: "aa:bb:cc:dd:ee:ff"}

func TestFindReservation(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{"reservation-get": {found}}}

	reservation, err := newClient(t, kea).FindReservation(t.Context(), key)

	require.NoError(t, err)
	assert.Equal(t, client.Reservation{ReservationKey: key, IPAddress: "10.0.0.10", Hostname: "old"}, reservation)
	assertRequests(t, kea, getRequest)
}

func TestFindReservationErrors(t *testing.T) {
	cases := map[string]struct {
		reply    string
		sentinel error
		message  string
	}{
		"no such reservation": {notFound, client.ErrNotFound, "Host not found."},
		"missing hook library": {
			`[{"result": 2, "text": "'reservation-get' command not supported."}]`,
			client.ErrUnsupportedCommand, "libdhcp_host_cmds.so",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"reservation-get": {tc.reply}}}

			_, err := newClient(t, kea).FindReservation(t.Context(), key)

			require.ErrorIs(t, err, tc.sentinel)
			require.ErrorContains(t, err, tc.message)
		})
	}
}

func TestAddReservation(t *testing.T) {
	kea := &fakeKea{}

	err := newClient(t, kea).AddReservation(t.Context(), client.Reservation{ReservationKey: key, IPAddress: "10.0.0.10"})

	require.NoError(t, err)
	assertRequests(t, kea,
		`{"command": "reservation-add", "arguments": {"operation-target": "memory",
			"reservation": {"subnet-id": 1, "hw-address": "aa:bb:cc:dd:ee:ff", "ip-address": "10.0.0.10"}}}`,
		writeRequest,
	)
}

func TestRejectedReservationIsNotSaved(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{
		"reservation-add": {`[{"result": 1, "text": "IPv4 subnet with ID of '9' is not configured"}]`},
	}}

	err := newClient(t, kea).AddReservation(t.Context(), client.Reservation{SubnetID: 9, HWAddress: key.HWAddress})

	require.ErrorContains(t, err, "IPv4 subnet with ID of '9' is not configured")
	assert.NotErrorAs(t, err, new(*client.UnsavedError))
	assert.Len(t, kea.requests(), 1)
}

func TestFailedSave(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{
		"config-write": {`[{"result": 1, "text": "Unable to open file"}]`},
	}}

	err := newClient(t, kea).AddReservation(t.Context(), client.Reservation{ReservationKey: key})

	require.ErrorAs(t, err, new(*client.UnsavedError))
	require.ErrorContains(t, err, "Unable to open file")
}

func TestSetReservationKeepsOtherSettings(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{"reservation-get": {found}}}

	err := newClient(t, kea).SetReservation(t.Context(), client.Reservation{ReservationKey: key, IPAddress: "10.0.0.11"})

	require.NoError(t, err)
	assertRequests(t, kea,
		getRequest,
		delRequest,
		`{"command": "reservation-add", "arguments": {"operation-target": "memory",
			"reservation": {"subnet-id": 1, "hw-address": "aa:bb:cc:dd:ee:ff", "ip-address": "10.0.0.11",
			"next-server": "10.0.0.2", "user-context": {"owner": "ops"}}}}`,
		writeRequest,
	)
}

func TestSetReservationRestoresTheOldOneWhenRejected(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{
		"reservation-get": {found},
		"reservation-add": {`[{"result": 1, "text": "There's already a reservation for this address"}]`},
	}}

	err := newClient(t, kea).SetReservation(t.Context(), client.Reservation{ReservationKey: key, IPAddress: "10.0.0.11"})

	require.ErrorContains(t, err, "There's already a reservation for this address")

	requests := kea.requests()
	require.Len(t, requests, 5)
	assert.JSONEq(t, delRequest, requests[3])
	assert.JSONEq(t, restoreRequest, requests[4])
}

func TestSetReservationReportsAFailedRestore(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{
		"reservation-get": {found},
		"reservation-add": {`[{"result": 1, "text": "rejected"}]`, `[{"result": 1, "text": "still broken"}]`},
	}}

	err := newClient(t, kea).SetReservation(t.Context(), client.Reservation{ReservationKey: key})

	require.ErrorContains(t, err, "rejected")
	require.ErrorContains(t, err, "still broken")
}

// An unanswered command may have been applied, so the old reservation is put back and saved.
func TestSetReservationWithoutAnAnswer(t *testing.T) {
	cases := map[string]struct {
		dropped  string
		requests []string
	}{
		"to the delete": {"reservation-del", []string{
			"reservation-get", "reservation-del", "reservation-del", "reservation-add", "config-write",
		}},
		"to the add": {"reservation-add", []string{
			"reservation-get", "reservation-del", "reservation-add", "reservation-del", "reservation-add", "config-write",
		}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"reservation-get": {found}, tc.dropped: {drop}}}

			err := newClient(t, kea).SetReservation(t.Context(), client.Reservation{ReservationKey: key})

			require.ErrorAs(t, err, new(*client.UnansweredError))
			assert.NotErrorAs(t, err, new(*client.UnsavedError))
			assert.Equal(t, tc.requests, kea.commands(t))
			assert.JSONEq(t, restoreRequest, kea.requests()[len(tc.requests)-2])
		})
	}
}

// A write that reached the server runs to the end, even when its caller gives up.
func TestCanceledWriteIsCompletedAndSaved(t *testing.T) {
	cases := map[string]string{"during the delete": "reservation-del", "during the add": "reservation-add"}

	for name, command := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			kea := &fakeKea{replies: map[string][]string{"reservation-get": {found}}, onCommand: map[string]func(){command: cancel}}

			err := newClient(t, kea).SetReservation(ctx, client.Reservation{ReservationKey: key})

			require.NoError(t, err)
			assert.Equal(t, []string{"reservation-get", "reservation-del", "reservation-add", "config-write"}, kea.commands(t))
		})
	}
}

// Nothing was sent to change the server, so there is nothing to save or write again.
func TestSetReservationWithoutTheCurrentOne(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{"reservation-get": {drop}}}

	err := newClient(t, kea).SetReservation(t.Context(), client.Reservation{ReservationKey: key})

	require.Error(t, err)
	assert.NotErrorAs(t, err, new(*client.UnansweredError))
	assert.Equal(t, []string{"reservation-get"}, kea.commands(t))
}

func TestSetReservationAddsAMissingOne(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{"reservation-get": {notFound}}}

	err := newClient(t, kea).SetReservation(t.Context(), client.Reservation{ReservationKey: key, Hostname: "new"})

	require.NoError(t, err)
	assertRequests(t, kea,
		getRequest,
		`{"command": "reservation-add", "arguments": {"operation-target": "memory",
			"reservation": {"subnet-id": 1, "hw-address": "aa:bb:cc:dd:ee:ff", "hostname": "new"}}}`,
		writeRequest,
	)
}

// Deleting a reservation that is already gone still saves, which persists a delete that wasn't saved.
func TestDeleteMissingReservation(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{"reservation-del": {`[{"result": 3, "text": "Host not deleted."}]`}}}

	err := newClient(t, kea).DeleteReservation(t.Context(), key)

	require.NoError(t, err)
	assertRequests(t, kea, delRequest, writeRequest)
}

func TestReservationByOtherIdentifiers(t *testing.T) {
	cases := map[string]struct {
		key, stored client.ReservationKey
		field       string
		sent, kept  string
	}{
		"client ID": {
			client.ReservationKey{SubnetID: 1, ClientID: "01:aa:bb"},
			client.ReservationKey{SubnetID: 1, ClientID: "01AABB"},
			"client-id", "01:aa:bb", "01AABB",
		},
		"DUID": {
			client.ReservationKey{SubnetID: 1, DUID: "00:01:aa"},
			client.ReservationKey{SubnetID: 1, DUID: "00:01:aa"},
			"duid", "00:01:aa", "00:01:aa",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			query := `"arguments": {"subnet-id": 1, "identifier-type": "` + tc.field + `", "identifier": "` + tc.sent +
				`", "operation-target": "memory"}}`
			reply := `[{"result": 0, "text": "Host found.", "arguments": {"subnet-id": 1, "` + tc.field + `": "` +
				tc.kept + `", "hostname": "old"}}]`
			kea := &fakeKea{replies: map[string][]string{"reservation-get": {reply, reply}}}
			keaClient := newClient(t, kea)

			found, err := keaClient.FindReservation(t.Context(), tc.key)
			require.NoError(t, err)
			assert.Equal(t, client.Reservation{ReservationKey: tc.stored, Hostname: "old"}, found)

			require.NoError(t, keaClient.SetReservation(t.Context(),
				client.Reservation{ReservationKey: tc.key, Hostname: "new"}))
			require.NoError(t, keaClient.DeleteReservation(t.Context(), tc.key))

			assertRequests(t, kea,
				`{"command": "reservation-get", `+query,
				`{"command": "reservation-get", `+query,
				`{"command": "reservation-del", `+query,
				`{"command": "reservation-add", "arguments": {"operation-target": "memory",
					"reservation": {"subnet-id": 1, "`+tc.field+`": "`+tc.kept+`", "hostname": "new"}}}`,
				writeRequest,
				`{"command": "reservation-del", `+query,
				writeRequest,
			)
		})
	}
}
