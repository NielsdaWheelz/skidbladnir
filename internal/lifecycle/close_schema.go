package lifecycle

const closeSchema = `
CREATE TABLE workspace_restore (singleton INTEGER PRIMARY KEY CHECK(singleton=1), operation TEXT NOT NULL, incarnation TEXT NOT NULL, plan BLOB NOT NULL, bindings BLOB, checkpoint BLOB) STRICT;
CREATE TABLE predecessor_family (singleton INTEGER PRIMARY KEY CHECK(singleton=1), digest TEXT NOT NULL, ledger BLOB NOT NULL) STRICT;
CREATE TABLE predecessor_parent (child TEXT PRIMARY KEY REFERENCES instance(id), parent BLOB NOT NULL, parent_incarnation TEXT, edge_key TEXT NOT NULL) STRICT;
CREATE TABLE edge (
 parent TEXT NOT NULL REFERENCES instance(id), admission TEXT NOT NULL UNIQUE,
 request BLOB NOT NULL, state TEXT NOT NULL CHECK(state IN ('reserved','linked','canceled','retired')),
 child BLOB, PRIMARY KEY(parent,admission)
);
CREATE INDEX edge_parent_state ON edge(parent,state);
CREATE TABLE birth_admission (
 id TEXT PRIMARY KEY, launch TEXT NOT NULL, incarnation TEXT NOT NULL,
 request BLOB NOT NULL, phase TEXT NOT NULL, child BLOB, child_instance TEXT, parent_settled INTEGER NOT NULL DEFAULT 0 CHECK(parent_settled IN (0,1)),
 UNIQUE(incarnation,launch)
);
CREATE UNIQUE INDEX birth_child ON birth_admission(child_instance) WHERE child_instance IS NOT NULL;
CREATE TABLE close_plan (
 incarnation TEXT NOT NULL, id TEXT NOT NULL, plan BLOB NOT NULL,
 PRIMARY KEY(incarnation,id)
);
CREATE TABLE close_attempt (
 plan_incarnation TEXT NOT NULL, plan TEXT NOT NULL, id TEXT NOT NULL,
 decision TEXT NOT NULL CHECK(decision IN ('preparing','commit','abort')),
 PRIMARY KEY(plan_incarnation,plan,id),
 FOREIGN KEY(plan_incarnation,plan) REFERENCES close_plan(incarnation,id)
);
CREATE UNIQUE INDEX close_live_attempt ON close_attempt(plan_incarnation,plan) WHERE decision!='abort';
CREATE TABLE participant (
 root TEXT NOT NULL, plan_incarnation TEXT NOT NULL, plan TEXT NOT NULL,
 attempt TEXT NOT NULL, instance TEXT NOT NULL REFERENCES instance(id),
 digest TEXT NOT NULL, phase TEXT NOT NULL, receipt BLOB NOT NULL,
 PRIMARY KEY(root,plan_incarnation,plan,attempt,instance)
);
CREATE UNIQUE INDEX participant_fence ON participant(instance) WHERE phase IN ('prepared','dispatching','unresolved');
`
