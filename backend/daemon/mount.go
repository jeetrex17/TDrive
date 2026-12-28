package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"TDrive/backend/mountcontroller"
)

type daemonMountController interface {
	Start(context.Context, mountcontroller.Drive, mountcontroller.StartOptions) (mountcontroller.Status, error)
	Status() mountcontroller.Status
	Stop(context.Context) (mountcontroller.Status, error)
	Close(context.Context) error
}

var errMountChoiceRequired = errors.New("choose encryption for new files on mounted My Drive")

func (s *Server) startMount(ctx context.Context, request MountStartRequest) (MountResponse, error) {
	release, err := s.acquireMountLifecycle(ctx)
	if err != nil {
		return MountResponse{}, fmt.Errorf("mount: wait for encryption transition: %w", err)
	}
	defer release()

	controller, err := s.ensureMountController()
	if err != nil {
		return MountResponse{}, err
	}
	existing := controller.Status()
	drive, err := s.mountDrive(ctx, request.Selector, existing)
	if err != nil {
		return MountResponse{}, err
	}
	options, err := mountOptions(request, drive, existing)
	if err != nil {
		return MountResponse{Drive: Drive{ID: drive.ID}}, err
	}

	slog.Info("daemon: starting mount", "drive_id", drive.ID, "mode", options.Mode, "encrypted", drive.Encrypted)
	status, err := controller.Start(ctx, drive, options)
	if errors.Is(err, mountcontroller.ErrEncryptionPasswordRequired) {
		// A prompt ends this request. Never hold the lifecycle gate while
		// waiting for input or retry against a newly selected active drive.
		return MountResponse{Drive: Drive{ID: drive.ID}}, err
	}
	if err != nil {
		slog.Warn("daemon: mount start failed", "drive_id", drive.ID, "error", err)
	} else {
		slog.Info("daemon: mount start finished", "drive_id", drive.ID, "phase", status.Phase, "mounted", status.Mounted)
	}
	return mountResponse(status, s.driveFromMountStatus(status)), err
}

func (s *Server) mountDrive(ctx context.Context, selector string, existing mountcontroller.Status) (mountcontroller.Drive, error) {
	pinned := mountStatusOwnsPinnedDrive(existing)
	selector = strings.TrimSpace(selector)
	var drive Drive
	var err error
	switch {
	case selector != "":
		drive, err = s.resolveDrive(selector)
	case pinned:
		drive = s.driveFromMountStatus(existing)
	default:
		drive, err = s.activeDrive()
	}
	if err != nil {
		return mountcontroller.Drive{}, err
	}

	target := mountcontroller.Drive{ID: drive.ID, Title: drive.Title, Kind: drive.Kind}
	if pinned {
		if drive.ID != existing.DriveID {
			return mountcontroller.Drive{}, fmt.Errorf("%w: eject the mounted drive first", mountcontroller.ErrConflict)
		}
		target.Encrypted = existing.DriveEncrypted
		target.EncryptionUnlocked = existing.DriveEncryptionUnlocked
		return target, nil
	}
	policy, err := s.engine.ResolveMountEncryptionPolicy(ctx, drive.ID, drive.Kind, s.mountEncryptionPolicyRefresh, s.warnf)
	if err != nil {
		return mountcontroller.Drive{}, err
	}
	target.Encrypted = policy.Encrypted
	target.EncryptionUnlocked = policy.Unlocked
	return target, nil
}

func mountOptions(in MountStartRequest, drive mountcontroller.Drive, existing mountcontroller.Status) (mountcontroller.StartOptions, error) {
	opts := mountcontroller.StartOptions{Mode: mountcontroller.Mode(in.Mode), WindowsDrive: in.WindowsDrive}
	pinned := mountStatusOwnsPinnedDrive(existing)
	if pinned {
		if opts.WindowsDrive == "" {
			opts.WindowsDrive = existing.WindowsDrive
		}
		if opts.Mode == mountcontroller.ModeAuto {
			opts.Mode = existing.Mode
		} else if opts.Mode != existing.Mode {
			return opts, fmt.Errorf("%w: eject the drive and mount it again to change the mount mode", mountcontroller.ErrConflict)
		}
		opts.PlaintextNewFiles = existing.PlaintextNewFiles
	}
	eligible := drive.Kind == mountcontroller.DriveKindPersonal && drive.Encrypted &&
		(opts.Mode == mountcontroller.ModeAuto || opts.Mode == mountcontroller.ModeReadWrite)
	switch in.NewFiles {
	case "":
	case MountAsk:
		if !pinned && eligible && drive.EncryptionUnlocked {
			return opts, errMountChoiceRequired
		}
	case MountEncrypted, MountPlaintext:
		if !eligible {
			return opts, fmt.Errorf("%w: the encryption choice requires a writable My Drive with a vault", ErrInvalidRequest)
		}
		// An explicit choice cannot be fulfilled by a read-only fallback.
		opts.Mode = mountcontroller.ModeReadWrite
		opts.PlaintextNewFiles = in.NewFiles == MountPlaintext
		if pinned && opts.PlaintextNewFiles != existing.PlaintextNewFiles {
			return opts, fmt.Errorf("%w: eject the drive and mount it again to change encryption for new files", mountcontroller.ErrConflict)
		}
	default:
		return opts, fmt.Errorf("%w: unknown encryption choice for new files", ErrInvalidRequest)
	}
	return opts, nil
}

func mountStatusOwnsPinnedDrive(status mountcontroller.Status) bool {
	return status.Running || status.Mounted ||
		status.Phase == mountcontroller.PhasePreparing ||
		status.Phase == mountcontroller.PhaseAttaching ||
		status.Phase == mountcontroller.PhaseDraining ||
		status.Phase == mountcontroller.PhaseDetaching
}

func (s *Server) mountStatus() MountResponse {
	controller := s.currentMountController()
	if controller == nil {
		return MountResponse{Phase: string(mountcontroller.PhaseStopped)}
	}
	status := controller.Status()
	return mountResponse(status, s.driveFromMountStatus(status))
}

func (s *Server) stopMount(ctx context.Context) (MountResponse, error) {
	release, err := s.acquireMountLifecycle(ctx)
	if err != nil {
		return MountResponse{}, fmt.Errorf("mount: wait for encryption transition: %w", err)
	}
	defer release()
	return s.stopMountLocked(ctx)
}

func (s *Server) stopMountLocked(ctx context.Context) (MountResponse, error) {
	controller := s.currentMountController()
	if controller == nil {
		return MountResponse{Phase: string(mountcontroller.PhaseStopped)}, nil
	}
	slog.Info("daemon: stopping mount")
	status, err := controller.Stop(ctx)
	if err != nil {
		slog.Warn("daemon: mount stop failed", "error", err)
	} else {
		slog.Info("daemon: mount stopped", "phase", status.Phase)
	}
	return mountResponse(status, s.driveFromMountStatus(status)), err
}

func (s *Server) stopMountServer(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if err := s.mountLifecycle.Lock(ctx); err != nil {
		return err
	}
	defer s.mountLifecycle.Unlock()
	if s.mountLifecycleTerminal {
		return nil
	}
	s.mountLifecycleTerminal = true
	return s.stopMountServerLocked(ctx)
}

func (s *Server) stopMountServerLocked(ctx context.Context) error {
	controller := s.currentMountController()
	if controller == nil {
		return nil
	}
	return controller.Close(ctx)
}

func (s *Server) ensureMountController() (daemonMountController, error) {
	if s == nil {
		return nil, fmt.Errorf("mount: daemon is not ready")
	}
	s.mountMu.Lock()
	defer s.mountMu.Unlock()
	if s.mountController != nil {
		return s.mountController, nil
	}
	controller, err := mountcontroller.New(s.engine)
	if err != nil {
		slog.Error("daemon: mount controller construction failed", "error", err)
		return nil, err
	}
	slog.Debug("daemon: mount controller constructed")
	s.mountController = controller
	return controller, nil
}

func (s *Server) currentMountController() daemonMountController {
	if s == nil {
		return nil
	}
	s.mountMu.Lock()
	defer s.mountMu.Unlock()
	return s.mountController
}

func (s *Server) driveFromMountStatus(status mountcontroller.Status) Drive {
	if status.DriveID == 0 {
		return Drive{}
	}
	active := int64(0)
	if s != nil && s.engine != nil {
		active = s.engine.ActiveChannelID()
	}
	return Drive{
		ID:     status.DriveID,
		Title:  status.DriveTitle,
		Kind:   status.DriveKind,
		Active: status.DriveID == active,
	}
}

func mountResponse(status mountcontroller.Status, drive Drive) MountResponse {
	var policy MountNewFiles
	if status.Mode == mountcontroller.ModeReadWrite && mountStatusOwnsPinnedDrive(status) {
		policy = MountPlaintext
		if status.DriveEncrypted && !status.PlaintextNewFiles {
			policy = MountEncrypted
		}
	}
	return MountResponse{
		NewFiles:        policy,
		Running:         status.Running,
		Mounted:         status.Mounted,
		Phase:           string(status.Phase),
		Mode:            string(status.Mode),
		WriteState:      string(status.WriteState),
		AcceptingWrites: status.AcceptingWrites,
		ActiveWrites:    status.ActiveWrites,
		Label:           status.Label,
		Location:        status.Location,
		Error:           status.Error,
		Drive:           drive,
		WindowsDrive:    status.WindowsDrive,
	}
}
