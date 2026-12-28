package core

// What waits in the chat for this node's operator, for the operator of a linked machine: usually
// the same person, at another desk. They read the questions and the proposals that wait here, and
// the threads of those, and answer them as this node's operator. Nothing else of the chat is open
// by this: no list of channels, no search, and no thread that waits for somebody else. An agent
// over there never gets it, whoever it acts for.
//
// Two rights, of which neither brings the other along, cover the channels of their groups, private
// ones too, and without a scope all of them and the operator's direct messages. Full trust has
// both, once this node's operator was told of it (tellOfPeerHumanChat). The switch per machine
// (db.PeerHumanChat) shuts it whatever its rights.
const PermHumanChatRead = "human.chat.read"

const PermHumanChatAnswer = "human.chat.answer"

const PeerHumanChatAnswerPath = "/api/human-chat/answer"
