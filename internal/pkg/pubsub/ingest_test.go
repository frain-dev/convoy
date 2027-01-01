package pubsub

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/frain-dev/convoy"
	"github.com/frain-dev/convoy/api/models"
	"github.com/frain-dev/convoy/datastore"
	common "github.com/frain-dev/convoy/internal/pkg/pubsub/const"
	"github.com/frain-dev/convoy/mocks"
	log "github.com/frain-dev/convoy/pkg/logger"
	"github.com/frain-dev/convoy/pkg/msgpack"
	"github.com/frain-dev/convoy/queue"
)

func TestIngestHandlerPreservesNumberPrecision(t *testing.T) {
	ctrl := gomock.NewController(t)

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().ProjectEnabled("project-id").Return(true)

	var event models.BroadcastEvent
	queuer := mocks.NewMockQueuer(ctrl)
	queuer.EXPECT().Write(gomock.Any(), convoy.CreateBroadcastEventProcessor, convoy.CreateEventQueue, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ convoy.TaskName, _ convoy.QueueName, job *queue.Job) error {
			return msgpack.DecodeMsgPack(job.Payload, &event)
		})

	metadata, err := msgpack.EncodeMsgPack(map[string]string{common.ConvoyMessageTypeHeader: "broadcast"})
	require.NoError(t, err)

	i := &Ingest{licenser: licenser, queue: queuer, log: log.New("convoy", log.LevelError)}
	source := &datastore.Source{UID: "source-id", ProjectID: "project-id"}
	msg := `{"event_type":"invoice.paid","data":{"id":1234567890123456789,"items":[{"id":9007199254740993}]}}`

	require.NoError(t, i.handler(context.Background(), source, msg, metadata))
	require.Equal(t, `{"id":1234567890123456789,"items":[{"id":9007199254740993}]}`, string(event.Data))
}
