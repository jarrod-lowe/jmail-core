package api

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/creating"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/account"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/listeners"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
	"golang.org/x/sync/errgroup"
)

// Startup answers GET /v1/startup, with who the caller is, their accounts and the types of message. rdk has read which
// accounts those are, and each is read with credentials for that account alone. Whose login it is takes others still. The
// reads are side by side, as a client waits for this.
func (h *Handler) Startup(
	ctx context.Context, request api.StartupRequest, caller limits.Limits,
) (api.StartupReply, error) {
	ids := caller.Accounts()
	if len(ids) == 0 {
		return api.Startup403{Body: forbidden()}, nil
	}
	accounts := make([]api.Account, len(ids))
	group, ctx := errgroup.WithContext(ctx)
	var user users.User
	group.Go(func() (err error) {
		user, err = h.user(ctx, request.Caller, caller)
		return err
	})
	for i, id := range ids {
		group.Go(func() error {
			var err error
			accounts[i], err = h.account(ctx, id, caller)
			return err
		})
	}
	var manifests []contract.Manifest
	group.Go(func() (err error) {
		manifests, err = h.manifests(ctx, caller)
		return err
	})
	switch err := group.Wait(); {
	case errors.Is(err, users.ErrNobody):
		return api.Startup403{Body: forbidden()}, nil
	case err != nil:
		return nil, err
	}
	for i := range accounts {
		accounts[i].Types = accountTypes(manifests)
	}
	all := h.words(manifests)
	version, err := all.Version()
	if err != nil {
		return nil, err
	}
	defaults, err := ownrules.StartingVersion()
	if err != nil {
		return nil, err
	}
	ruleParts, err := h.rulePartsVersion(manifests)
	if err != nil {
		return nil, err
	}
	return api.Startup200{Body: api.Startup{
		User:     api.User{Id: user.ID, Name: user.Name},
		Accounts: accounts, Places: places(), Types: messageTypes(manifests),
		Words:        api.WordsVersion{Version: api.WordsStamp(version), Languages: all.Languages()},
		DefaultRules: api.DefaultRulesVersion{Version: api.DefaultRulesStamp(defaults)},
		RuleParts:    api.RulePartsVersion{Version: ruleParts},
	}}, nil
}

// places are the same for every account. Which a client may move a thread to changes with core's release.
func places() []api.Place {
	found := labels.Places()
	list := make([]api.Place, len(found))
	for i, l := range found {
		list[i] = api.Place{
			Id: l.ID, Icon: l.Icon, Tab: unlessEmpty(l.Tab), Order: int64(i + 1), CanMoveTo: labels.IsPlaceByHand(l.ID),
		}
	}
	return list
}

// messageTypes are the parts of the manifests that are for clients.
func messageTypes(manifests []contract.Manifest) []api.MessageType {
	list := make([]api.MessageType, len(manifests))
	for i, m := range manifests {
		list[i] = api.MessageType{
			Type: m.Type, Icon: string(m.Icon), Tone: string(m.Tone), Audience: string(m.Audience), AddressKinds: m.AddressKinds,
			Compose: formOf(m.Compose),
		}
	}
	return list
}

// formOf is a type's form for a client, with every limit, so that a client needs to know none of core's.
func formOf(c *contract.Compose) *api.Form {
	if c == nil {
		return nil
	}
	form := &api.Form{
		Finish: string(c.Finish), Attachments: c.Attachments, Fields: make([]api.FormField, len(c.Fields)),
		AddressFormats: make(map[string]api.AddressFormat, len(c.AddressFormats)),
	}
	for kind, format := range c.AddressFormats {
		form.AddressFormats[kind] = api.AddressFormat(format)
	}
	for i, f := range c.Fields {
		length, items := f.Limits()
		form.Fields[i] = api.FormField{
			Field: string(f.Field), Kind: string(f.Kind), Required: f.Required, MaxLength: unlessZero(length),
			AddressKinds: f.AddressKinds, MaxItems: unlessZero(items),
		}
		for _, format := range f.Formats {
			form.Fields[i].Formats = append(form.Fields[i].Formats, string(format))
		}
	}
	return form
}

func unlessZero(n int) *int64 {
	if n == 0 {
		return nil
	}
	return new(int64(n))
}

// accountTypes says which of the types with a form can be created. So far that is the same for every account.
func accountTypes(manifests []contract.Manifest) []api.AccountType {
	list := []api.AccountType{}
	for _, m := range manifests {
		if m.Compose != nil {
			can, why := creating.Can(m.Compose)
			list = append(list, api.AccountType{Type: m.Type, Create: can, Why: unlessEmpty(string(why))})
		}
	}
	return list
}

// user is who the caller's login belongs to.
func (h *Handler) user(ctx context.Context, login httpapi.Login, caller limits.Limits) (users.User, error) {
	config, err := caller.OwnLogin(ctx)
	if err != nil {
		return users.User{}, err
	}
	return users.Of(ctx, dynamodb.NewFromConfig(config), h.table, users.Login{Issuer: login.Issuer, Subject: login.Subject})
}

func (h *Handler) account(ctx context.Context, id string, caller limits.Limits) (api.Account, error) {
	config, err := caller.OneAccount(ctx, id)
	if err != nil {
		return api.Account{}, err
	}
	client := dynamodb.NewFromConfig(config)
	var settings rows.Settings
	counted := labels.Counted()
	counts := make([]api.ListCount, len(counted))
	var inbox lists.Page
	var own []ownlabels.Label
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		settings, err = rows.ReadSettings(ctx, client, h.table, id)
		return err
	})
	for i, list := range counted {
		group.Go(func() error {
			totals, err := lists.Sum(ctx, client, h.table, id, list)
			counts[i] = api.ListCount{List: list, Total: totals.Total, Unread: totals.Unread}
			return err
		})
	}
	group.Go(func() (err error) {
		inbox, err = lists.Read(ctx, client, h.table, id, labels.Inbox, "")
		return err
	})
	group.Go(func() (err error) {
		own, err = ownlabels.Read(ctx, client, h.table, id)
		return err
	})
	if err := group.Wait(); err != nil {
		return api.Account{}, err
	}
	names := make([]api.LabelName, len(own))
	for i, l := range own {
		names[i] = api.LabelName{Id: api.LabelId(l.ID), Name: api.LabelText(l.Name)}
	}
	return api.Account{
		Id: id, Name: settings.Name, Language: settings.Language, TimeZone: account.TimeZone, DayStartsAt: account.DayStartsAt, Inbox: threadPage(inbox), Labels: names,
		LiveChannel: listeners.Channel(h.channels, id),
		Counts:      counts, Totals: inboxTotals(counts),
	}, nil
}

// inboxTotals is what startup said before it had counts. The web app needs it until it uses those.
func inboxTotals(counts []api.ListCount) api.PlaceTotals {
	for _, c := range counts {
		if c.List == labels.Inbox {
			return api.PlaceTotals{Inbox: api.Totals{Total: c.Total, Unread: c.Unread}}
		}
	}
	return api.PlaceTotals{}
}
