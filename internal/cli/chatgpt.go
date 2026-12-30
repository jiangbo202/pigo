package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
	"github.com/jiangbo202/pigo/internal/session"
)

var errChatGPTLogin = errors.New("run /login openai and choose Continue with ChatGPT")

func (r *invocation) setChatGPTModels(account chatgpt.Account) error {
	r.Models = r.Models.WithoutProvider(chatgpt.Provider)
	r.chatGPTAccountID = account.ClientID
	if len(account.Models) == 0 {
		return nil
	}
	metadata := make([]model.Metadata, 0, len(account.Models))
	for _, choice := range account.Models {
		metadata = append(metadata, choice.Metadata())
	}
	var err error
	r.Models, err = r.Models.WithProviders("ChatGPT plan", model.Provider{
		ID: chatgpt.Provider, Protocol: chatgpt.Protocol, Credential: "ChatGPT", Models: metadata, Client: chatgpt.New(),
	})
	return err
}

func (r *invocation) loginChatGPT(ctx context.Context, journal *session.Journal, id string) error {
	host, err := config.ChatGPTHost(r.agentDir)
	if err != nil {
		return err
	}
	auth, err := config.LoadChatGPTAuth(r.agentDir)
	if err != nil {
		return err
	}
	previous := auth.Accounts[id]
	if id != "" && previous.ClientID == "" {
		return errChatGPTLogin
	}
	client := chatgpt.New()
	account, err := client.Login(ctx, host, previous, func(link string) error {
		fmt.Fprintln(r.Diagnostics, "Opening ChatGPT in your browser. Complete authorization there or press Esc to cancel.")
		browser := "xdg-open"
		if runtime.GOOS == "darwin" {
			browser = "open"
		}
		browserCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := exec.CommandContext(browserCtx, browser, link).Run(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("could not open the system browser for ChatGPT sign-in")
		}
		return nil
	})
	if err != nil {
		return err
	}
	account.Models, err = client.Models(ctx, account.Access)
	if err != nil || ctx.Err() != nil {
		return errors.Join(err, ctx.Err())
	}
	account.ModelsUpdated = time.Now().UTC()
	err = config.UpdateChatGPTAuth(r.agentDir, func(auth *config.ChatGPTAuth) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if existing := auth.Accounts[account.ClientID]; existing.ClientID != "" && existing.Subject != account.Subject {
			return false, errors.New("ChatGPT account did not match the saved registration")
		}
		// A simultaneous logout or reauthorization must not be silently overwritten.
		if id != "" && auth.Accounts[id].Refresh != previous.Refresh {
			return false, errors.New("the ChatGPT login changed in another Pigo process, please retry")
		}
		auth.Accounts[account.ClientID] = account
		auth.Active = account.ClientID
		return true, nil
	})
	if err != nil {
		return err
	}
	if err := r.setChatGPTModels(account); err != nil {
		return err
	}
	fmt.Fprintln(r.Diagnostics, "Signed in to ChatGPT as", chatGPTAccountLabel(account, true))
	if len(account.Models) == 0 {
		fmt.Fprintln(r.Diagnostics, "This ChatGPT account has no selectable models.")
		return nil
	}
	name := r.effectiveModel(journal)
	if _, err := r.Models.Lookup(name); !strings.HasPrefix(name, "chatgpt/") || err != nil {
		r.selectModel(journal, "chatgpt/"+account.Models[0].Slug, false)
	}
	fmt.Fprintln(r.Diagnostics, "Use /model to choose a model from your ChatGPT plan. Usage: https://chatgpt.com/settings/usage")
	return nil
}

func chatGPTAccountLabel(account chatgpt.Account, active bool) string {
	name := account.Email
	if name == "" {
		name = "ChatGPT account"
	}
	if len(account.ClientID) >= 8 {
		name += " · " + account.ClientID[len(account.ClientID)-8:]
	}
	if active && account.Refresh != "" {
		name += " · active"
	} else if account.Refresh == "" {
		name += " · signed out"
	}
	return name
}

func (r invocation) chatGPTToken(ctx context.Context) (chatgpt.Tokens, error) {
	if err := ctx.Err(); err != nil {
		return chatgpt.Tokens{}, err
	}
	auth, err := config.LoadChatGPTAuth(r.modelDir())
	if err != nil {
		return chatgpt.Tokens{}, err
	}
	account := auth.Accounts[auth.Active]
	if account.Refresh == "" || account.ClientID != r.chatGPTAccountID {
		return chatgpt.Tokens{}, errChatGPTLogin
	}
	if account.Access != "" && time.Until(account.Expires) > time.Minute {
		return account.Tokens, nil
	}
	var tokens chatgpt.Tokens
	err = config.UpdateChatGPTAuth(r.modelDir(), func(auth *config.ChatGPTAuth) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		current := auth.Accounts[auth.Active]
		if current.ClientID != account.ClientID || current.Refresh == "" {
			return false, errChatGPTLogin
		}
		tokens = current.Tokens
		if current.Access != "" && time.Until(current.Expires) > time.Minute {
			return false, nil
		}
		// The server can consume the old token before returning its replacement.
		// Once started under the auth lock, let the request finish on the client's
		// own timeout so we can save the replacement even if the caller cancels.
		refreshed, err := chatgpt.New().Refresh(context.WithoutCancel(ctx), current)
		if err != nil {
			return false, fmt.Errorf("%w. To reconnect, %s", err, errChatGPTLogin)
		}
		// The prior ID token was verified at sign-in. Refresh never replaces
		// the account identity or the verified ID token.
		refreshed.ID = current.ID
		tokens = refreshed
		current.Tokens = refreshed
		auth.Accounts[auth.Active] = current
		return true, nil
	})
	if err == nil {
		err = ctx.Err()
	}
	return tokens, err
}

func (r *invocation) logoutChatGPT(ctx context.Context, journal *session.Journal) error {
	var unconfirmed bool
	err := config.UpdateChatGPTAuth(r.agentDir, func(auth *config.ChatGPTAuth) (bool, error) {
		account := auth.Accounts[auth.Active]
		if account.Refresh == "" {
			return false, errors.New("no active ChatGPT login")
		}
		unconfirmed = chatgpt.New().Revoke(ctx, account) != nil
		account.Tokens = chatgpt.Tokens{}
		account.Models = nil
		account.ModelsUpdated = time.Time{}
		auth.Accounts[auth.Active] = account
		auth.Active = ""
		return true, nil
	})
	if err != nil {
		return err
	}
	name := r.effectiveModel(journal)
	if err := r.setChatGPTModels(chatgpt.Account{}); err != nil {
		return err
	}
	if strings.HasPrefix(name, "chatgpt/") {
		r.selectModel(journal, r.DefaultModel, false)
	}
	fmt.Fprintln(r.Diagnostics, "Signed out of ChatGPT on this device.")
	if unconfirmed {
		fmt.Fprintln(r.Diagnostics, "Remote revocation could not be confirmed. You can disconnect Pigo at https://chatgpt.com/settings/usage")
	}
	return nil
}
