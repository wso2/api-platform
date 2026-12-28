// The "Steps to Verify" checklist on feature issues, as one definition shared by
// the workflows that read it (design-done-label.yml, enforce-feature-checklist-on-close.yml).
//
// Each step's `title` is the bold text that starts its checkbox line in
// .github/ISSUE_TEMPLATE/new-feature.yml and reclassify-feature-issues.yml.
// `requires` lists the steps that must be done first; a step ticked before them
// is not "satisfied" and gets no label. Requirements only count steps that are
// present in the issue, so issues created from an older template, without the
// Specification, Threat Model or Peer Review steps, keep working.

const STEPS = [
  {
    title: 'Specification',
    label: 'Spec Done',
    color: 'c5def5',
    description: 'Specification has been written and reviewed before the design.',
    requires: [],
  },
  {
    title: 'Design Document',
    label: 'Design Done',
    color: '0075ca',
    description: 'Design document has been created and reviewed.',
    requires: ['Specification'],
  },
  {
    title: 'Design Mail',
    label: 'Mail Sent',
    color: 'e4e669',
    description: 'Design mail has been sent.',
    requires: ['Design Document'],
  },
  {
    title: 'Threat Model',
    label: 'Threat Model Done',
    color: 'b60205',
    description: 'Threat model of the design has been done and reviewed, with findings fixed or tracked.',
    requires: ['Design Document'],
  },
  {
    title: 'Code Review',
    label: 'Code Review Done',
    color: '0e8a16',
    description: "All code changes have been reviewed and approved according to the project's review standards.",
    requires: ['Design Mail', 'Threat Model'],
  },
  {
    title: 'Testing Complete',
    label: 'Testing Done',
    color: '5319e7',
    description: 'Adequate unit, integration, and/or end-to-end tests have been written and are passing.',
    requires: ['Code Review'],
  },
  {
    title: 'Documentation Review',
    label: 'Doc Review Done',
    color: '1d76db',
    description: 'Documentation has been updated for the feature, reviewed and merged.',
    requires: ['Design Document'],
  },
  {
    title: 'Peer Review',
    label: 'Peer Review Done',
    color: 'fbca04',
    description: 'Someone who did not build the feature has used it end to end from the published documentation.',
    requires: ['Documentation Review', 'Testing Complete'],
  },
  {
    title: 'Feature Complete',
    label: 'Feature Complete',
    color: '0052cc',
    description: 'Every verification step is done and the feature is ready for release.',
    requires: [
      'Specification', 'Design Document', 'Design Mail', 'Threat Model', 'Code Review',
      'Testing Complete', 'Documentation Review', 'Peer Review',
    ],
  },
];

function stepLine(title, checkedOnly) {
  const box = checkedOnly ? '\\[[xX]\\]' : '\\[[ xX]\\]';
  return new RegExp(`^\\s*[-*]\\s+${box}\\s+\\*{0,2}${title}\\*{0,2}`, 'm');
}

// Reads the checklist from an issue body. For every step it reports whether the
// step is present, ticked, and satisfied (ticked with all its present
// prerequisites satisfied), and which prerequisites are still missing.
function evaluate(body) {
  const text = body || '';
  const byTitle = new Map();
  for (const step of STEPS) {
    byTitle.set(step.title, {
      ...step,
      present: stepLine(step.title, false).test(text),
      checked: stepLine(step.title, true).test(text),
    });
  }
  // STEPS lists every step after the steps it requires, so one pass suffices.
  for (const step of byTitle.values()) {
    step.missing = step.requires.filter(t => byTitle.get(t).present && !byTitle.get(t).satisfied);
    step.satisfied = step.present && step.checked && step.missing.length === 0;
  }
  const steps = [...byTitle.values()];
  return {
    hasChecklist: steps.some(s => s.present),
    steps,
    outOfOrder: steps.filter(s => s.checked && !s.satisfied),
    notDone: steps.filter(s => s.present && !s.satisfied),
  };
}

module.exports = { STEPS, evaluate };
