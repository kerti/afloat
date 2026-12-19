package httpserver

import (
	"context"

	"github.com/kerti/afloat/backend/internal/api"
)

// The Backup surface is in the contract before it is built, so that no later
// slice edits the contract for it (#321). The generated interface needs a method
// for each operation, and until its slice lands each answers a bare 501: no
// body, no code. They are all here, and only here, so that a slice finds the
// ones it replaces in one place.
//
// A slice that builds an operation deletes its method from this file, deletes
// the 501 from the operation in contract/openapi.yaml, deletes its row from
// stubRequests in backup_stubs_test.go, and adds a delegating method to Server in
// server.go as every other operation has. #330's tests assert that none remain,
// and this file is deleted with the last of them.

func (s *Server) ListBackups(_ context.Context, _ api.ListBackupsRequestObject) (api.ListBackupsResponseObject, error) {
	return api.ListBackups501Response{}, nil
}

func (s *Server) TakeBackup(_ context.Context, _ api.TakeBackupRequestObject) (api.TakeBackupResponseObject, error) {
	return api.TakeBackup501Response{}, nil
}

func (s *Server) DownloadBackup(_ context.Context, _ api.DownloadBackupRequestObject) (api.DownloadBackupResponseObject, error) {
	return api.DownloadBackup501Response{}, nil
}

func (s *Server) InspectUploadedBackup(_ context.Context, _ api.InspectUploadedBackupRequestObject) (api.InspectUploadedBackupResponseObject, error) {
	return api.InspectUploadedBackup501Response{}, nil
}

func (s *Server) InspectStoredBackup(_ context.Context, _ api.InspectStoredBackupRequestObject) (api.InspectStoredBackupResponseObject, error) {
	return api.InspectStoredBackup501Response{}, nil
}

func (s *Server) InspectOffsiteBackup(_ context.Context, _ api.InspectOffsiteBackupRequestObject) (api.InspectOffsiteBackupResponseObject, error) {
	return api.InspectOffsiteBackup501Response{}, nil
}

func (s *Server) RestoreBackup(_ context.Context, _ api.RestoreBackupRequestObject) (api.RestoreBackupResponseObject, error) {
	return api.RestoreBackup501Response{}, nil
}

func (s *Server) GetOffsiteSettings(_ context.Context, _ api.GetOffsiteSettingsRequestObject) (api.GetOffsiteSettingsResponseObject, error) {
	return api.GetOffsiteSettings501Response{}, nil
}

func (s *Server) SaveOffsiteSettings(_ context.Context, _ api.SaveOffsiteSettingsRequestObject) (api.SaveOffsiteSettingsResponseObject, error) {
	return api.SaveOffsiteSettings501Response{}, nil
}

func (s *Server) RemoveOffsiteSettings(_ context.Context, _ api.RemoveOffsiteSettingsRequestObject) (api.RemoveOffsiteSettingsResponseObject, error) {
	return api.RemoveOffsiteSettings501Response{}, nil
}

func (s *Server) TestOffsiteSettings(_ context.Context, _ api.TestOffsiteSettingsRequestObject) (api.TestOffsiteSettingsResponseObject, error) {
	return api.TestOffsiteSettings501Response{}, nil
}

func (s *Server) ListOffsiteBackups(_ context.Context, _ api.ListOffsiteBackupsRequestObject) (api.ListOffsiteBackupsResponseObject, error) {
	return api.ListOffsiteBackups501Response{}, nil
}
