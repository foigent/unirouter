package modelcapabilityqualification

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeepSeekInlineJPEGRejectsResponseFromDifferentImage(t *testing.T) {
	const model, cache = "deepseek-flash", "cache-usage.deepseek-v4.v1"
	wire := chatInlineJPEGWire{outputField: "max_tokens", outputLimit: chatInlineJPEGProbeOutputLimit, thinking: "disabled"}
	red, err := buildChatInlineJPEGChallenge(model, cache, [6]byte{}, wire)
	require.NoError(t, err)
	green, err := buildChatInlineJPEGChallenge(model, cache, [6]byte{1, 1, 1, 1, 1, 1}, wire)
	require.NoError(t, err)
	require.NotEqual(t, red.Body, green.Body)
	const redResponse = `{"model":"deepseek-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"111111"}}],"usage":{"prompt_tokens":100,"completion_tokens":4,"total_tokens":104,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":100}}`
	_, _, err = red.Observe("application/json", strings.NewReader(redResponse))
	require.NoError(t, err)
	_, _, err = green.Observe("application/json", strings.NewReader(redResponse))
	require.ErrorContains(t, err, "image challenge")
}

func TestDeepSeek128JPEGObservationSeparatesFinishAnswerAndUsage(t *testing.T) {
	wire := chatInlineJPEGWire{outputField: "max_tokens", outputLimit: DeepSeekJPEGOutputLimit, thinking: "disabled", reportDeepSeek128: true}
	challenge, err := buildChatInlineJPEGChallenge("deepseek-flash", "cache-usage.deepseek-v4.v1", [6]byte{0, 0, 3, 0, 2, 1}, wire)
	require.NoError(t, err)
	require.Contains(t, string(challenge.Body), `"max_tokens":128`)
	for _, tc := range []struct {
		name, model, finish, text, detail, expectedFinish, code string
		completion, total, observed                             int
	}{
		{"completed within new ceiling", "deepseek-flash", "stop", "114132", "", "stop", "", 128, 228, 128},
		{"truncated at old ceiling", "deepseek-flash", "length", "114", "", "length", "finish_reason", 24, 124, 24},
		{"explicit zero output", "deepseek-flash", "content_filter", "", "", "content_filter", "usage_total", 0, 100, 0},
		{"wrong tile", "deepseek-flash", "stop", "114131", "", "stop", "vision_answer_wrong_code", 6, 106, 6},
		{"punctuation", "deepseek-flash", "stop", "1,1,4\n1,3,2", "", "stop", "vision_answer_format", 6, 106, 6},
		{"incomplete answer", "deepseek-flash", "stop", "114", "", "stop", "vision_answer_mismatch", 3, 103, 3},
		{"missing reason", "deepseek-flash", "", "114132", "", "missing", "finish_reason", 6, 106, 6},
		{"unexpected reason", "deepseek-flash", "private provider reason", "114132", "", "unknown", "finish_reason", 6, 106, 6},
		{"thinking while disabled", "deepseek-flash", "stop", "114132", `,"completion_tokens_details":{"reasoning_tokens":1}`, "stop", "reasoning_content", 6, 106, 6},
		{"above approved limit", "deepseek-flash", "stop", "114132", "", "stop", "usage_total", 129, 229, 129},
		{"inconsistent totals", "deepseek-flash", "stop", "114132", "", "", "usage_total", 6, 107, -1},
		{"wrong model", "deepseek-pro", "stop", "114132", "", "", "usage_total", 6, 106, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"model":%q,"choices":[{"finish_reason":%q,"message":{"role":"assistant","content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":%d,"total_tokens":%d,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":100%s}}`,
				tc.model, tc.finish, tc.text, tc.completion, tc.total, tc.detail)
			result := challenge.ObserveDeepSeek128("application/json", strings.NewReader(body))
			require.Equal(t, tc.code, result.ContractErrorCode)
			require.Equal(t, tc.expectedFinish, result.FinishReason)
			if tc.observed < 0 {
				require.Empty(t, result.Usage.Authority)
			} else {
				require.Equal(t, "upstream", result.Usage.Source)
				require.Equal(t, 100, result.Usage.PromptTokens)
				require.Equal(t, tc.observed, result.Usage.CompletionTokens)
				require.Equal(t, tc.total, result.Usage.TotalTokens)
			}
		})
	}
}

func TestDeepSeekClearGridExhaustiveWireAndStrictScores(t *testing.T) {
	const model, cache = "deepseek-flash", "cache-usage.deepseek-v4.v1"
	wire := chatInlineJPEGWire{outputField: "max_tokens", outputLimit: 128, thinking: "disabled", reportDeepSeek128: true, visibleGrid: true}
	repeated := 0
	for value := range 4096 {
		var seed [6]byte
		for cell := range seed {
			seed[cell] = byte(value >> (2 * cell) & 3)
		}
		challenge, err := buildChatInlineJPEGChallenge(model, cache, seed, wire)
		require.NoError(t, err)
		evidence, err := challenge.VerifyProviderJPEG(challenge.Body)
		require.NoError(t, err, "pattern %d", value)
		require.True(t, evidence.DecodedMatch)
		if evidence.AdjacentSameColor {
			repeated++
		}
	}
	require.Equal(t, 3508, repeated)
	clear, err := buildChatInlineJPEGChallenge(model, cache, [6]byte{}, wire)
	require.NoError(t, err)
	wire.visibleGrid = false
	old, err := buildChatInlineJPEGChallenge(model, cache, [6]byte{}, wire)
	require.NoError(t, err)
	_, err = clear.VerifyProviderJPEG(old.Body)
	require.Error(t, err, "colors alone must not satisfy the clear-grid contract")
	_, err = old.VerifyProviderJPEG(old.Body)
	require.NoError(t, err, "unchanged historic wire still verifies as historic")
	swapped, err := buildChatInlineJPEGChallenge(model, cache, [6]byte{1, 1, 1, 1, 1, 1}, wire)
	require.NoError(t, err)
	_, err = old.VerifyProviderJPEG(swapped.Body)
	require.Error(t, err, "the requested image must match its in-memory answer")
	for _, tc := range []struct {
		answer, code string
		count        int
	}{
		{"111111", "", 6},
		{"111112", "vision_answer_wrong_code", 5},
		{"222222", "vision_answer_wrong_code", 0},
		{"111,111", "vision_answer_format", 6},
		{"11111", "vision_answer_mismatch", -1},
		{"the answer is 111111", "vision_answer_mismatch", -1},
	} {
		response := fmt.Sprintf(`{"model":"deepseek-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":4,"total_tokens":104,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":100}}`, tc.answer)
		outcome := clear.ObserveDeepSeek128("application/json", strings.NewReader(response))
		require.Equal(t, tc.code, outcome.ContractErrorCode)
		count := outcome.MatchedCells
		if tc.count < 0 {
			require.Nil(t, count)
		} else {
			require.NotNil(t, count)
			require.Equal(t, tc.count, *count)
		}
	}
}
