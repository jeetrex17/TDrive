package app

import (
	"errors"

	authsvc "TDrive/backend/services/auth"
)

func (a *App) interactiveLogin() (*authsvc.Interactive, error) {
	if a.engine == nil || a.ctx == nil || a.ctx.Err() != nil {
		return nil, errors.New("TDrive is still starting. Try again.")
	}
	return a.engine.AuthService().Interactive, nil
}

func (a *App) CheckLoginStatus() bool {
	state, err := a.CheckSessionState()
	return err == nil && state == "authorized"
}

func (a *App) CheckSessionState() (string, error) {
	if a.logoutComplete.Load() {
		return "restart_required", nil
	}
	if a.authReady.Load() {
		return "authorized", nil
	}
	login, err := a.interactiveLogin()
	if err != nil {
		return "", err
	}
	state, err := login.SessionState(a.ctx)
	if err == nil && state == "authorized" {
		a.markAuthenticated()
	}
	return state, err
}

func (a *App) StartQRLogin(attemptID string) error {
	login, err := a.interactiveLogin()
	if err != nil {
		return err
	}
	return login.Start(a.ctx, "", attemptID)
}

func (a *App) LoginPhoneNumber(phoneNumber, attemptID string) error {
	if phoneNumber == "" {
		return errors.New("Enter your phone number.")
	}
	login, err := a.interactiveLogin()
	if err != nil {
		return err
	}
	return login.Start(a.ctx, phoneNumber, attemptID)
}

func (a *App) SubmitCode(code, attemptID string) error {
	login, err := a.interactiveLogin()
	if err != nil {
		return err
	}
	return login.Code(attemptID, code)
}

func (a *App) SubmitPassword(password, attemptID string) error {
	login, err := a.interactiveLogin()
	if err != nil {
		return err
	}
	return login.Password(attemptID, password)
}

func (a *App) CancelLogin(attemptID string) string {
	login, err := a.interactiveLogin()
	if err != nil {
		return "stale"
	}
	return login.Cancel(attemptID)
}

func (a *App) stopLogin() {
	if a.engine != nil {
		a.engine.AuthService().Interactive.Close()
	}
}
