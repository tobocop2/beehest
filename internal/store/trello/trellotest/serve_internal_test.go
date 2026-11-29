package trellotest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestServe_AnAnswerThatIsNotJSONIsAServerError(t *testing.T) {
	t.Parallel()

	fake := New(t)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, basePath+"/cards/x", http.NoBody)
	request.Header.Set("Authorization", fmt.Sprintf(`OAuth oauth_consumer_key=%q, oauth_token=%q`, Key, Token))

	recorded := httptest.NewRecorder()
	fake.serve(func(*http.Request) (int, any) { return http.StatusOK, make(chan int) })(recorded, request)

	assert.Equal(t, http.StatusInternalServerError, recorded.Code)
	assert.Contains(t, recorded.Body.String(), "unsupported type")
}
