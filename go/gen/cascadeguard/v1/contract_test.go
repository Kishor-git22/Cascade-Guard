package cascadeguardv1_test

import (
	"testing"

	"google.golang.org/protobuf/proto"

	pb "github.com/Kishor-git22/Cascade-Guard/go/gen/cascadeguard/v1"
)

func roundTrip[T proto.Message](t *testing.T, in T, out T) {
	t.Helper()
	b, err := proto.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := proto.Unmarshal(b, out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !proto.Equal(in, out) {
		t.Fatalf("round trip changed the message:\n in: %v\nout: %v", in, out)
	}
}

func TestMessagesRoundTrip(t *testing.T) {
	decision := &pb.Decision{
		TicketId: "t-1", Intent: "card_arrival",
		Action: pb.Action_ACTION_ANSWER_FAQ, Route: pb.Route_ROUTE_SMALL,
		Confidence: 0.97, PredSet: []string{"card_arrival"},
	}
	cases := []struct {
		name    string
		in, out proto.Message
	}{
		{"classify request", &pb.ClassifyRequest{TicketId: "t-1", Text: "where is my card", Mode: pb.Mode_MODE_ROUTER}, &pb.ClassifyRequest{}},
		{"classify decision", &pb.ClassifyResponse{Result: &pb.ClassifyResponse_Decision{Decision: decision}}, &pb.ClassifyResponse{}},
		{"classify needs llm", &pb.ClassifyResponse{Result: &pb.ClassifyResponse_NeedsLlm{NeedsLlm: &pb.NeedsLlm{
			TicketId: "t-2", RedactedText: "card <CARD> charged twice",
			PredSet: []string{"transaction_charged_twice", "card_payment_wrong_amount"}, Confidence: 0.41,
		}}}, &pb.ClassifyResponse{}},
		{"finalize", &pb.FinalizeRequest{TicketId: "t-2", Intent: "transaction_charged_twice", Action: pb.Action_ACTION_ASK_DETAILS, Valid: true, CostUsd: 0.0004}, &pb.FinalizeRequest{}},
		{"verify audit", &pb.VerifyAuditResponse{Ok: false, Rows: 10, FirstBadSeq: 7}, &pb.VerifyAuditResponse{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { roundTrip(t, tc.in, tc.out) })
	}
}

func TestEnumsDefaultToUnspecified(t *testing.T) {
	var req pb.ClassifyRequest
	if req.GetMode() != pb.Mode_MODE_UNSPECIFIED {
		t.Fatalf("zero mode = %v, want MODE_UNSPECIFIED", req.GetMode())
	}
	var d pb.Decision
	if d.GetAction() != pb.Action_ACTION_UNSPECIFIED || d.GetRoute() != pb.Route_ROUTE_UNSPECIFIED {
		t.Fatalf("zero decision has action %v route %v", d.GetAction(), d.GetRoute())
	}
}
