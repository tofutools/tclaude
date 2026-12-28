package core

// PeerUploadChunk is the most one chunk carries. Only the chunk route's
// request may be this large (peerViewBodyLimit); every other peer view
// request but a drawing board export keeps fedPeerViewBodyLimit.
const PeerUploadChunk = 512 << 10
