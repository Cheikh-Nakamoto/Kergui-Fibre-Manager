package admin

import (
	"errors"
	"fmt"
	"net/http"

	kernelerrors "github.com/agile-factory/kernel/kernel/errors"
	"github.com/agile-factory/kernel/kernel/response"
	"github.com/google/uuid"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/admin/actionlog"
	licusecase "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
)

// The passes that wait for a box: a « Geste commercial » given « à la
// prochaine connexion », or a web purchase made without a serial. Until a
// box takes them they are payments with no box; support can apply them to
// a box now, or take one back.
//
//	POST /api/v1/admin/support/accounts/{accountId}/waiting/bind               {boxId, reason}
//	POST /api/v1/admin/support/accounts/{accountId}/waiting/{paymentId}/cancel {reason}

type bindWaitingRequest struct {
	BoxID  string `json:"boxId"`
	Reason string `json:"reason"`
}

// bindWaiting applies every waiting pass of the account to one box, in the
// order they were paid, as the app's sign-in on that box would.
func (m *Module) bindWaiting(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tenant, acc, ok := m.supportAccount(w, r)
	if !ok {
		return
	}
	var req bindWaitingRequest
	if !decode(w, r, &req) {
		return
	}
	reason, ok := reasonOf(w, req.Reason)
	if !ok {
		return
	}
	box, ok := parseBox(w, req.BoxID)
	if !ok {
		return
	}
	sub, n, err := m.cfg.Support.BindWaitingPasses(ctx, acc.ID, string(box))
	if errors.Is(err, licusecase.ErrNotFound) {
		response.Error(w, kernelerrors.Conflict("no pass is waiting for a box on this account"))
		return
	}
	if err != nil {
		passError(w, err)
		return
	}
	actionlog.Record(ctx, m.cfg.Audit, actionlog.Gesture{
		Kind: actionlog.KindWaitingPassBound, TenantID: tenant,
		TargetType: actionlog.TargetAccount, TargetID: string(acc.ID),
		Reason: reason,
		Summary: fmt.Sprintf("%d pass en attente appliqué(s) à la box %s : %s jusqu’au %s",
			n, box, tierName(sub.Tier), day(sub.ExpiresAt)),
		Details: map[string]any{"box": string(box), "passes": n, "phone": string(acc.Phone)},
	})
	notified := m.notify(ctx, tenant, "Pass activé",
		fmt.Sprintf("Votre pass %s est actif sur la box %s jusqu’au %s.", tierName(sub.Tier), box, frDay(sub.ExpiresAt)))
	response.JSON(w, http.StatusOK, map[string]any{
		"boxId": sub.BoxID, "tier": sub.Tier, "expiresAt": sub.ExpiresAt, "bound": n, "notified": notified,
	})
}

// cancelWaiting takes back one waiting pass: its payment is cancelled and
// no box will get it. A refund is made outside the hub.
func (m *Module) cancelWaiting(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tenant, acc, ok := m.supportAccount(w, r)
	if !ok {
		return
	}
	id := r.PathValue("paymentId")
	if _, err := uuid.Parse(id); err != nil {
		response.Error(w, kernelerrors.BadRequest("not a payment id"))
		return
	}
	var req revokeRequest
	if !decode(w, r, &req) {
		return
	}
	reason, ok := reasonOf(w, req.Reason)
	if !ok {
		return
	}
	pay, err := m.cfg.Support.CancelWaitingPass(ctx, acc.ID, id)
	if errors.Is(err, licusecase.ErrNotFound) {
		response.Error(w, kernelerrors.NotFound("no such waiting pass: already on a box, or cancelled"))
		return
	}
	if err != nil {
		passError(w, err)
		return
	}
	summary := fmt.Sprintf("Pass en attente %s retiré (%s)", pay.PassCode, acc.Phone)
	if pay.AmountXOF > 0 {
		summary += fmt.Sprintf(", %d F payés à rembourser hors du site", pay.AmountXOF)
	}
	actionlog.Record(ctx, m.cfg.Audit, actionlog.Gesture{
		Kind: actionlog.KindWaitingPassCancelled, TenantID: tenant,
		TargetType: actionlog.TargetPayment, TargetID: pay.ID,
		Reason: reason, Summary: summary,
		Details: map[string]any{"pass": pay.PassCode, "provider": pay.Provider, "amountXof": pay.AmountXOF,
			"phone": string(acc.Phone), "account": string(acc.ID)},
	})
	response.JSON(w, http.StatusOK, map[string]any{
		"paymentId": pay.ID, "passCode": pay.PassCode, "amountXof": pay.AmountXOF, "provider": pay.Provider,
	})
}
