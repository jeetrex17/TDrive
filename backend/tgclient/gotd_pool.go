package tgclient

// MediaPoolSize bounds the download connections per data center.
const MediaPoolSize = 4

// UploadThreads lets gotd prepare the next parts while the current ones
// are in flight. This is also the shared budget across all accounts.
const UploadThreads = 8
