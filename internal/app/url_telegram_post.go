package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"TDrive/backend/channelsource"
	"TDrive/backend/core"
	"TDrive/backend/projection"
	fileservice "TDrive/backend/services/file"
	"github.com/google/uuid"
)

// Public Telegram post links (https://t.me/<channel>/<post>) are not
// downloaded over HTTP: the attachment is copied inside Telegram into My
// Drive with the same journaled, permission-checked source copy that the
// Telegram sources browser uses. Nothing is re-uploaded.

var (
	errTelegramPostEncrypted = errors.New("Telegram posts are copied without vault encryption; turn off encryption for this import")
	errTelegramPostNotFound  = errors.New("this Telegram post has no file that can be saved")
)

// telegramPostPageSize is how many messages around the post are read to find
// it; posts without media are skipped by the source page.
const telegramPostPageSize = 10

// parseTelegramPostURL accepts t.me/<channel>/<post> and the /s/ preview form
// on t.me and telegram.me. Private /c/ links, invites and bare channels are
// not posts.
func parseTelegramPostURL(raw string) (channel string, postID int64, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || parsed.Port() != "" {
		return "", 0, false
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "t.me", "www.t.me", "telegram.me", "www.telegram.me":
	default:
		return "", 0, false
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) == 3 && parts[0] == "s" {
		parts = parts[1:]
	}
	if len(parts) != 2 || parts[0] == "c" || parts[0] == "s" || strings.HasPrefix(parts[0], "+") || parts[0] == "joinchat" {
		return "", 0, false
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || id <= 0 || id > math.MaxInt32 || strconv.FormatInt(id, 10) != parts[1] {
		return "", 0, false
	}
	return parts[0], id, true
}

func isTelegramPostURL(raw string) bool {
	_, _, ok := parseTelegramPostURL(raw)
	return ok
}

type telegramPostTarget struct {
	source    channelsource.SourceInfo
	accountID int64
	item      *channelsource.MediaItem
}

// findTelegramPost resolves the channel and, when it is already connected,
// the post's attachment. connect adds the channel to Telegram sources first.
func (a *App) findTelegramPost(ctx context.Context, rawURL string, connect bool) (telegramPostTarget, error) {
	channel, postID, ok := parseTelegramPostURL(rawURL)
	if !ok || a.drives == nil {
		return telegramPostTarget{}, fileservice.ErrURLDownloadInvalid
	}
	engine := a.drives.engine()
	if engine == nil {
		return telegramPostTarget{}, errBackendUnavailable
	}
	sources, err := a.drives.sourceService()
	if err != nil {
		return telegramPostTarget{}, err
	}
	accountID, err := engine.ActorID(ctx)
	if err != nil || accountID <= 0 {
		return telegramPostTarget{}, errors.New("sign in to Telegram to save posts")
	}
	info, err := sources.ResolvePublicSource(ctx, "https://t.me/"+channel)
	if err != nil {
		return telegramPostTarget{}, err
	}
	target := telegramPostTarget{source: info, accountID: accountID}
	if info.Protected {
		return target, channelsource.ErrCopyNotAllowed
	}
	if !info.Connected {
		if !connect {
			return target, nil
		}
		if a.drives.connectSourceGate == nil {
			return target, errBackendUnavailable
		}
		info, err = sources.ConnectSourceWithGate(ctx, info.PeerKind, info.PeerID, channel, accountID, a.drives.connectSourceGate)
		if err != nil {
			return target, err
		}
		target.source = info
	}
	page, err := sources.PageSourceScoped(ctx, info.PeerKind, info.PeerID, postID+1, telegramPostPageSize, "", "", accountID, info.Generation)
	if err != nil {
		return target, err
	}
	for index := range page.Items {
		if page.Items[index].MsgID == postID {
			item := page.Items[index]
			target.item = &item
			return target, nil
		}
	}
	return target, errTelegramPostNotFound
}

// resolveTelegramPostPreflight reviews a post link without side effects: a
// channel that is not connected yet is only named, and connected on import.
func (a *App) resolveTelegramPostPreflight(ctx context.Context, rawURL string) fileservice.URLImportPreflightResult {
	result := fileservice.URLImportPreflightResult{URL: strings.TrimSpace(rawURL), Size: -1, Platform: "Telegram"}
	target, err := a.findTelegramPost(ctx, rawURL, false)
	title := target.source.Title
	if title == "" {
		title = target.source.Username
	}
	switch {
	case err != nil:
		result.State = fileservice.URLImportPreflightUnavailable
		result.Message = telegramPostMessage(err)
	case target.item == nil:
		result.State = fileservice.URLImportPreflightTelegram
		result.Name = "Post from " + title
		result.Message = fmt.Sprintf("Saving adds %s to your Telegram sources and copies the post's file into My Drive without re-uploading it.", title)
	case target.item.CopyIdentity == "":
		result.State = fileservice.URLImportPreflightUnavailable
		result.Message = telegramPostBlockMessage(target.item.BlockReason)
	default:
		result.State = fileservice.URLImportPreflightTelegram
		result.Name = target.item.Name
		result.ContentType = target.item.MimeType
		result.Size = target.item.Size
		result.Message = "Copied inside Telegram from " + title + " into My Drive; nothing is re-uploaded."
	}
	return result
}

// importTelegramPost copies the post's attachment into My Drive. When My
// Drive is the open drive the reviewed folder is used; otherwise the copy
// lands in the My Drive root.
func (a *App) importTelegramPost(request URLImportRequest) UploadResult {
	name := "Telegram post"
	if request.Encrypt {
		return urlImportFailure(request.URL, errTelegramPostEncrypted)
	}
	if request.ExpectedChannelID == 0 || a.ActiveChannelID() != request.ExpectedChannelID {
		return urlImportFailure(request.URL, errors.New("upload destination changed"))
	}
	batchCtx, err := a.urlImportBatchBudget.reserveItem(request.BatchID)
	if err != nil {
		return urlImportFailure(request.URL, err)
	}
	ctx, finish := a.transfers.begin(batchCtx, uploadTransfer)
	defer finish()
	a.emit("url_import_stage", "copying")
	target, err := a.findTelegramPost(ctx, request.URL, true)
	if err != nil {
		return UploadResult{Result: operationFailureMessage(err, telegramPostMessage(err)), Failures: fileservice.NotSentFailures([]string{name}, err)}
	}
	if target.item == nil || target.item.CopyIdentity == "" {
		reason := errors.New(telegramPostBlockMessage(""))
		if target.item != nil {
			reason = errors.New(telegramPostBlockMessage(target.item.BlockReason))
		}
		return UploadResult{Result: operationFailure(reason), Failures: fileservice.NotSentFailures([]string{name}, reason)}
	}
	name = target.item.Name
	if request.Name != "" {
		name = request.Name
	}
	parentID := projection.RootParent
	if core.PersonalChannelID() == request.ExpectedChannelID && request.ParentID != "" {
		parentID = request.ParentID
	}
	input := []fileservice.SourceCopyInput{{
		Source: channelsource.CopySource{
			AccountID:  target.accountID,
			PeerKind:   target.source.PeerKind,
			PeerID:     target.source.PeerID,
			Generation: target.source.Generation,
			MsgID:      target.item.MsgID,
			Identity:   target.item.CopyIdentity,
		},
		Name: name,
	}}
	response, err := a.drives.SaveSourceCopies(ctx, target.accountID, core.PersonalChannelID(), parentID, input, true, uuid.NewString())
	if err == nil && response.NotStarted != "" {
		err = errors.New(response.NotStarted)
	}
	if err == nil && len(response.Results) == 1 && response.Results[0].Status == "failed" {
		err = errors.New(response.Results[0].Message)
	}
	if err != nil {
		return UploadResult{Result: operationFailure(err), Failures: fileservice.NotSentFailures([]string{name}, err)}
	}
	a.emit("url_import_stage", "uploading")
	return UploadResult{Result: operationSuccess()}
}

func telegramPostMessage(err error) string {
	switch {
	case errors.Is(err, channelsource.ErrPublicChannelUnavailable), errors.Is(err, channelsource.ErrInvalidPublicLink):
		return "This Telegram channel is private, unavailable, or not a public channel."
	case errors.Is(err, channelsource.ErrCopyNotAllowed):
		return "This channel does not allow saving its content."
	case errors.Is(err, errTelegramPostNotFound):
		return "This post has no file that can be saved (it may be text-only, a photo, or deleted)."
	case errors.Is(err, channelsource.ErrUnavailable):
		return "This Telegram channel is not available to your account."
	case err != nil:
		return err.Error()
	}
	return ""
}

func telegramPostBlockMessage(reason string) string {
	if reason != "" {
		return "Telegram does not allow this file to be saved: " + reason + "."
	}
	return "Telegram does not allow this file to be saved."
}
