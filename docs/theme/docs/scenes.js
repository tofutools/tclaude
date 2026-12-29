// scenes.js -- pictures in the texts that become scenes in the house. A scene has the name of its
// picture, so docs/assets/org-step-team.svg becomes 'org-step-team'. GitHub shows the picture.
//
// teams: who is in which room. names: what an agent is called in this text, where the house has
// another one. asleep: rooms that are switched off, and awake: who in them is not.

const names = { finn: 'tester', gia: 'developer', ivy: '…-ada', jon: '…-ben', 'cleo too': 'cleo' };
const webshop = ['ada', 'ben', 'cleo'], search = ['dora', 'eli'], sale = ['finn', 'gia'], app = ['ivy', 'jon', 'cleo too'];

export const scenes = {
  'org-step-one': { teams: { webshop: ['ada'] } },
  'org-step-team': { teams: { webshop } },
  'org-step-split': { teams: { webshop, search } },
  'org-step-sale': { teams: { webshop, search, 'summer-sale': sale }, names },
  'org-step-app': { teams: { webshop, search, 'summer-sale': sale, 'mobile-app': app }, names },
  'org-step-small': { teams: { webshop: ['ada', 'cleo'], search: ['dora'], 'mobile-app': app }, names, asleep: ['mobile-app'], awake: ['cleo too'] },
  'org-step-back': { teams: { webshop: ['ada', 'cleo', 'ben'], search: ['dora'], 'mobile-app': app }, names },
};
