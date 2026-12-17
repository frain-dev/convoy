package kafka

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/frain-dev/convoy/datastore"
	log "github.com/frain-dev/convoy/pkg/logger"
)

func TestVerify_ClosesConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	closedCh := make(chan error, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			closedCh <- acceptErr
			return
		}
		defer conn.Close()
		_, readErr := io.ReadAll(conn)
		closedCh <- readErr
	}()

	source := &datastore.Source{
		PubSub: &datastore.PubSubConfig{
			Kafka: &datastore.KafkaPubSubConfig{
				Brokers: []string{ln.Addr().String()},
			},
		},
	}

	k := New(source, nil, log.New("convoy", log.LevelInfo), nil, nil, "")
	require.NoError(t, k.Verify())

	select {
	case readErr := <-closedCh:
		require.NoError(t, readErr)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected Verify to close the dialed Kafka connection")
	}
}

func TestVerify_EmptyBrokersReturnsError(t *testing.T) {
	source := &datastore.Source{
		PubSub: &datastore.PubSubConfig{
			Kafka: &datastore.KafkaPubSubConfig{
				Brokers: nil,
			},
		},
	}

	k := New(source, nil, log.New("convoy", log.LevelInfo), nil, nil, "")
	require.Error(t, k.Verify())
}
