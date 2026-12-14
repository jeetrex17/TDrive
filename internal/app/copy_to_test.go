package app

import (
	"testing"

	"TDrive/backend/channelsource"
	"TDrive/backend/projection"
	fileservice "TDrive/backend/services/file"
	"TDrive/backend/tgclient"
)

func TestPrepareCopyRequestValidatesArguments(t *testing.T) {
	const accountID = 8080
	item := fileservice.SourceCopyInput{Name: "a.txt", Source: channelsource.CopySource{AccountID: accountID}}
	decrypt := item
	decrypt.Encryption = fileservice.SourceCopyDecrypt
	encrypt := item
	encrypt.Encryption = fileservice.SourceCopyEncrypt
	folder := &fileservice.CopyFolderSource{AccountID: accountID, DriveID: 1, FolderID: "d:x"}
	refused := map[string]CopyRequest{
		"no account":         {DriveID: 1, Encryption: copyEncryptionPlain, Items: []fileservice.SourceCopyInput{item}},
		"no drive":           {AccountID: accountID, Encryption: copyEncryptionPlain, Items: []fileservice.SourceCopyInput{item}},
		"no encryption":      {AccountID: accountID, DriveID: 1, Items: []fileservice.SourceCopyInput{item}},
		"no items":           {AccountID: accountID, DriveID: 1, Encryption: copyEncryptionPlain},
		"files and folder":   {AccountID: accountID, DriveID: 1, Encryption: copyEncryptionPlain, Items: []fileservice.SourceCopyInput{item}, Folder: folder},
		"decrypt no consent": {AccountID: accountID, DriveID: 1, Encryption: copyEncryptionPlain, Items: []fileservice.SourceCopyInput{decrypt}},
		"vault decrypt":      {AccountID: accountID, DriveID: 1, Encryption: copyEncryptionVault, AllowDecrypt: true, Items: []fileservice.SourceCopyInput{decrypt}},
		"plain encrypt":      {AccountID: accountID, DriveID: 1, Encryption: copyEncryptionPlain, Items: []fileservice.SourceCopyInput{encrypt}},
		"other folder owner": {AccountID: accountID + 1, DriveID: 1, Encryption: copyEncryptionPlain, Folder: folder},
	}
	for name, request := range refused {
		if _, _, err := prepareCopyRequest(&request); err == nil {
			t.Errorf("%s: request accepted", name)
		}
	}

	request := CopyRequest{AccountID: accountID, DriveID: 1, Encryption: copyEncryptionVault, Items: []fileservice.SourceCopyInput{item}}
	items, _, err := prepareCopyRequest(&request)
	if err != nil || len(items) != 1 || items[0].Encryption != fileservice.SourceCopyEncrypt || request.OperationID == "" {
		t.Fatalf("vault request = %+v, %q, %v", items, request.OperationID, err)
	}
	request = CopyRequest{AccountID: accountID, DriveID: 1, Encryption: copyEncryptionPlain, AllowDecrypt: true, Folder: folder}
	if _, encryption, err := prepareCopyRequest(&request); err != nil || encryption != fileservice.SourceCopyDecrypt {
		t.Fatalf("folder request encryption = %q, %v", encryption, err)
	}
}

func TestStartCopyRejectsForeignDestinations(t *testing.T) {
	const accountID, personalID, otherPersonalID, unknownID = 8080, 4001, 4005, 4009
	app, db := newSourceCopyTestApp(t, tgclient.NewFake(accountID), personalID)
	if err := projection.InsertChannel(db, projection.Channel{ChannelID: otherPersonalID, AccessHash: 5, Title: "Old", Kind: projection.KindPersonal}); err != nil {
		t.Fatal(err)
	}
	item := fileservice.SourceCopyInput{Name: "a.txt", Source: channelsource.CopySource{AccountID: accountID}}
	for _, request := range []CopyRequest{
		{AccountID: accountID, DriveID: otherPersonalID, Encryption: copyEncryptionPlain, Items: []fileservice.SourceCopyInput{item}},
		{AccountID: accountID, DriveID: unknownID, Encryption: copyEncryptionPlain, Items: []fileservice.SourceCopyInput{item}},
		{AccountID: accountID + 1, DriveID: personalID, Encryption: copyEncryptionPlain, Items: []fileservice.SourceCopyInput{item}},
	} {
		response, err := app.drives.StartCopy(t.Context(), request)
		if err != nil || response.NotStarted == "" || response.Operation.ID != "" {
			t.Fatalf("copy into %d as %d returned %+v, %v", request.DriveID, request.AccountID, response, err)
		}
	}
	if _, err := app.drives.ListCopyFolders(accountID, unknownID, projection.RootParent); err == nil {
		t.Fatal("folder picker accepted an unknown drive")
	}
	if _, err := app.drives.CreateCopyFolder(accountID, otherPersonalID, projection.RootParent, "New"); err == nil {
		t.Fatal("folder picker accepted another My Drive")
	}
}

func TestListCopyDestinationsReportsPostRights(t *testing.T) {
	const accountID, personalID, openID, closedID = 8080, 4001, 4002, 4003
	fake := tgclient.NewFake(accountID)
	fake.SeedJoinedBroadcastChannels(
		tgclient.JoinedBroadcastChannel{ID: openID, AccessHash: 21, Title: "Open"},
		tgclient.JoinedBroadcastChannel{ID: closedID, AccessHash: 22, Title: "Closed"},
	)
	fake.SetDrivePostAllowed(closedID, false)
	app, db := newSourceCopyTestApp(t, fake, personalID)
	for _, channel := range []projection.Channel{
		{ChannelID: openID, AccessHash: 21, Title: "Open", Kind: projection.KindShared},
		{ChannelID: closedID, AccessHash: 22, Title: "Closed", Kind: projection.KindShared},
	} {
		if err := projection.InsertChannel(db, channel); err != nil {
			t.Fatal(err)
		}
	}
	destinations, err := app.drives.ListCopyDestinations(accountID)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[int64]CopyDestination, len(destinations))
	for _, destination := range destinations {
		byID[destination.DriveID] = destination
	}
	if personal := byID[personalID]; personal.Kind != projection.KindPersonal || !personal.CanPost {
		t.Fatalf("My Drive destination = %+v", personal)
	}
	if open := byID[openID]; open.Kind != projection.KindShared || !open.CanPost {
		t.Fatalf("open drive destination = %+v", open)
	}
	if closed := byID[closedID]; closed.CanPost || closed.PostReason == "" {
		t.Fatalf("closed drive destination = %+v", closed)
	}
	if _, err := app.drives.ListCopyDestinations(accountID + 1); err == nil {
		t.Fatal("destinations listed for another account")
	}
}
