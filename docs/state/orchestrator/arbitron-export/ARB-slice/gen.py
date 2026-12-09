import json
GENV = {"ARB_GATE_IMAGE":"arbitron-dev-tools:latest","ARB_GATE_GOMODCACHE":"{{gomodcache}}","ARB_GATE_NPM_CACHE":"{{npmcache}}","ARB_GO_TEST_TIMEOUT":"60m","ARB_TEST_SEM_LIMIT":"2"}
PART="build,go-tests,race,dashboard,embedded-dist,scripts,format,layering,sqlc,secrets,tamper"
N=[]; E=[]
def node(d, err=None):
    if err: d["errorBehavior"]={"type":"route","errorNodeId":err}
    N.append(d)
def script(id, lib, args, label, timeout=600, env=None, err=None):
    c={"scriptFile":"@lib/arb/"+lib,"interpreter":"/bin/sh","args":args,"timeoutSeconds":timeout}
    if env: c["env"]=env; c["timeoutRetryScale"]=1
    node({"id":id,"type":"script","label":label,"config":c}, err)
def agent(id,tpl,profile,label,timeout=3600):
    node({"id":id,"type":"agent_call","label":label,"config":{"templateFile":tpl,"model_profile":profile,"timeoutSeconds":timeout}})
def cond(id,label,conds,default):
    node({"id":id,"type":"conditional","label":label,"config":{"conditions":[{"field":f,"operator":o,"value":v,"output":out} for f,o,v,out in conds],"defaultOutput":default}})
def tf(id,label,ops):
    node({"id":id,"type":"transform","label":label,"config":{"operations":[{"variable":v,"operation":o,"value":val} for v,o,val in ops]}})
def end(id,label,outcome,extra=()): tf(id,"Outcome: "+label,[("outcome","set",outcome)]+list(extra))
def e(s,t,o=None):
    d={"source":s,"target":t}
    if o: d["output"]=o
    E.append(d)

IMPL=("Implement {{task_title}} of the approved plan: its unchecked steps, in order, and nothing of any other task. "
      "Tick each step's box ([ ] to [x]) in the plan file as you finish it, in the same commit as its work.")
FINAL=("Every step of the plan is ticked, but the full gates fail on the finished slice (see the feedback). Fix the code "
       "so they pass: usually the root test, which must pass through the real entry point. Do not change the plan file.")
HARDEN=("Harden the slice's tests. The plan is complete and its full gates pass. Read the diff from {{init.base_sha}} and "
        "add tests for the unhappy paths of the behaviour this slice added: bad input, a failing dependency, edges and "
        "limits. Change production code only if a new test exposes a real defect, in the smallest way. Do not change the plan file.")
ERRFB=("The gates or the plan check could not judge your last pass: uncommitted changes, a rewritten branch history, "
       "or a missing plan file. Commit everything, only add commits on top of the branch, and keep the plan file.")

# ---------------- start
node({"id":"init","type":"script","label":"Create or resume the branch arb/<slug>","entrypoint":True,
      "config":{"scriptFile":"@lib/arb/init.sh","interpreter":"/bin/sh","args":[],"timeoutSeconds":600}})
tf("setup","Plan paths and counters",[
    ("plan_file","set","{{init.work_dir}}/{{plan_path}}"),("plans_dir","set","{{init.work_dir}}/{{plans_dir_path}}"),
    ("passes","set",0),("task_key","set",""),("task_index","set",0),("task_title","set",""),("task_instruction","set",""),
    ("last_rescue_task","set",""),("rescued","set","no"),("doer_family","set","glm"),("phase","set","implement"),
    ("feedback","set",""),("void_sig","set",""),("accepted_sha","set",""),("outcome","set","running"),
    ("g_mode","set","none"),("g_mode_next","set","none"),("g_head","set",""),("g_failed","set",""),("g_new","set",""),("g_evidence","set","")])
cond("fam-ok","branch_families is none or claude?",[("branch_families","eq","none","ok"),("branch_families","eq","claude","ok")],"bad")
end("end-bad-families","branch_families must be none or claude (from the books)","bad_input",[("bad_input","set","branch_families={{branch_families}}")])
e("init","setup"); e("setup","fam-ok"); e("fam-ok","slice","ok"); e("fam-ok","end-bad-families","bad")
script("slice","slice-check.sh",["--init-key","init"],"Check the slice plan (slice-check)",300)
cond("plan-ok","Plan verdict",[("slice.verdict","eq","pass","pass"),("slice.verdict","eq","halt","halt")],"reject")
end("end-rejected","the plan fails slice-check (back to ARB-epic)","plan_rejected",[("plan_violations","set","{{slice.violations}}")])
end("end-plan-halt","the plan holds a GAP: or DECISION: line (a decision request)","plan_halted",[("halts","set","{{slice.halts}}")])
tf("set-tier","The slice tier is the floor of every gate run",[("tier","set","{{slice.tier}}")])
cond("tier-ok","Slice tier recognised?",[("slice.tier","eq","R1","ok"),("slice.tier","eq","R2","ok"),("slice.tier","eq","R3","ok")],"bad")
e("tier-ok","set-tier","ok"); e("tier-ok","end-contract","bad")
e("slice","plan-ok"); e("plan-ok","tier-ok","pass"); e("plan-ok","end-plan-halt","halt"); e("plan-ok","end-rejected","reject")
agent("critic","plan-critic.md","ARB-judge-gpt","Plan critic (GPT)",2700)
script("read-critic","judge-verdict.sh",["--from","critic","--kind","review"],"Read the critic's verdict",60)
cond("critic-ok","Critic verdict",[("read-critic.verdict","eq","approve","approve"),("read-critic.verdict","eq","changes","changes")],"invalid")
end("end-plan-changes","the critic wants plan changes (back to ARB-epic)","plan_changes",[("critic_must_fix","set","{{read-critic.must_fix}}")])
end("end-critic-invalid","the plan critic gave no valid verdict","critic_invalid")
e("set-tier","base"); e("critic","read-critic"); e("read-critic","critic-ok")
e("critic-ok","accept-base","approve"); e("critic-ok","end-plan-changes","changes"); e("critic-ok","end-critic-invalid","invalid")
# The approved copy must be the plan as committed on the target (at base_sha), boxes apart: a resumed
# branch cannot bring its own plan. Ticks a resumed branch already carries are adopted; the full gates
# on the finished slice and ARB-review judge that work.
script("base","plan-progress.sh",["--init-key","init","--slice-key","slice","--since","{{init.base_sha}}"],"The plan is the one committed on the target",300,err="end-base-mismatch")
cond("base-ok","Committed plan is the approved plan?",[("base.verdict","eq","ok","ok")],"edited")
end("end-base-edited","the plan at HEAD differs from the approved one (commit the plan on the target)","plan_not_committed",[("detail","set","{{base.detail}}")])
end("end-base-mismatch","the plan is not the one committed on the target, or HEAD is not on the target's history","plan_not_on_target")
tf("accept-base","First accepted commit",[("accepted_sha","set","{{base.head_sha}}")])
e("base","base-ok"); e("base-ok","critic","ok"); e("base-ok","end-base-edited","edited"); e("accept-base","progress")

# ---------------- loop head: always at an accepted commit
script("progress","plan-progress.sh",["--init-key","init","--slice-key","slice"],"Next task of the approved plan",300)
# Every success edge is a positive match; anything a trusted script did not say plainly (a missing
# field, null, an unknown value) ends the run for a human: the scripts and the graph disagree.
end("end-contract","a script result the workflow does not recognise (scripts and workflow out of step?)","contract_error",
    [("detail","set","task {{task_key}}, phase {{phase}}; see the trace for the last script node")])
cond("prog-route","Plan state",[("progress.head_sha","neq","{{accepted_sha}}","drift"),("progress.verdict","neq","ok","bad"),
    ("progress.complete","eq",True,"complete"),("progress.complete","eq",False,"next")],"bad")
end("end-drift","HEAD moved off the accepted commit outside a pass","head_drift",[("detail","set","HEAD {{progress.head_sha}}, accepted {{accepted_sha}}")])
tf("pre-task","Next task (pass counted)",[("phase","set","implement"),("task_key","set","task-{{progress.next_task.index}}"),
    ("task_index","set","{{progress.next_task.index}}"),("task_title","set","{{progress.next_task.title}}"),
    ("task_instruction","set",IMPL),("passes","increment",1)])
e("progress","prog-route"); e("prog-route","end-contract","bad"); e("prog-route","end-drift","drift"); e("prog-route","pre-task","next"); e("prog-route","enter-final","complete")
cond("cap","Passes left?",[("passes","lte","{{max_passes}}","ok")],"exhausted")
end("end-pass-cap","doer passes exhausted","pass_cap",[("detail","set","{{task_key}}: {{feedback}}"),("last_gates","set","{{g_mode}} at {{g_head}}: failed {{g_failed}}; new failures {{g_new}}; evidence {{g_evidence}}")])
e("pre-task","cap"); e("cap","end-pass-cap","exhausted"); e("cap","pick-doer","ok")

# ---------------- doer (rescue sticky per task via mark.sh)
cond("pick-doer","Default or rescue doer",[("last_rescue_task","eq","{{task_key}}","rescue")],"default")
tf("pre-ds","Doer: GLM",[("doer_family","set","glm")])
tf("pre-cl","Doer: Claude rescue",[("doer_family","set","claude"),("rescued","set","yes")])
agent("doer","pass.md","ARB-LR-doer-glm","Doer pass (GLM)",7200)
agent("doer-rescue","pass.md","ARB-rescue-sonnet","Doer pass (rescue, Sonnet)",3600)
for a,h in (("doer","halt-doer"),("doer-rescue","halt-rescue")):
    script(h,"halt-check.sh",["--from",a],"Halt markers ("+a+")",60)
    cond("is-"+h,"Halted?",[(h+".halt","eq",True,"halt"),(h+".halt","eq",False,"go")],"bad")
    end("end-"+h,"a doer raised a GAP: or DECISION: (a decision request)","halted",
        [("halt_gaps","set","{{%s.gaps}}"%h),("halt_decisions","set","{{%s.decisions}}"%h),("detail","set","{{task_key}}")])
    e(a,h); e(h,"is-"+h); e("is-"+h,"end-"+h,"halt"); e("is-"+h,"gate-mode","go"); e("is-"+h,"end-contract","bad")
e("pick-doer","pre-ds","default"); e("pick-doer","pre-cl","rescue"); e("pre-ds","doer"); e("pre-cl","doer-rescue")

# ---------------- gates: per task everything but wiring; full once the plan is complete
cond("gate-mode","Gate mode",[("phase","eq","implement","part")],"full")
tf("gm-part","Gate mode: part",[("g_mode_next","set","gates-part")]); tf("gm-full","Gate mode: full",[("g_mode_next","set","gates-full")])
script("gates-part","gates.sh",["--init-key","init","--slice-key","slice","--only",PART],"Gates except wiring",5400,GENV,err="gates-error")
script("gates-full","gates.sh",["--init-key","init","--slice-key","slice"],"All gates",5400,GENV,err="gates-error")
for g in ("gates-part","gates-full"):
    tf("take-"+g,"Gate result",[("g_verdict","set","{{%s.verdict}}"%g),("g_judge","set","{{%s.judge_required}}"%g),
        ("g_failed","set","{{%s.failed}}"%g),("g_new","set","{{%s.new_failures}}"%g),("g_head","set","{{%s.head_sha}}"%g),
        ("g_evidence","set","{{%s.evidence_dir}}"%g),("g_mode","set",g)])
    e(g,"take-"+g); e("take-"+g,"gates-ok")
e("gate-mode","gm-part","part"); e("gate-mode","gm-full","full"); e("gm-part","gates-part"); e("gm-full","gates-full")
cond("gates-ok","Gates",[("g_verdict","eq","pass","pass"),("g_verdict","eq","partial","pass")],"fail")
tf("fb-fail","Feedback: gate failures",[("feedback","set","The last pass failed its gates ({{g_mode}}). Failed: {{g_failed}}. New failing tests: {{g_new}}. Logs: {{g_evidence}}/logs/")])
e("gates-ok","fb-fail","fail")

# ---------------- strikes: every one goes through mark.sh, then retries the same task
STRIKES=[("fail","fb-fail","gate_fail","{{g_failed}} {{g_new}}"),
         ("gerr","gates-error","gate_fail","gates_error {{phase}}"),
         ("perr","plancheck-error","gate_fail","plan_check_error {{phase}}"),
         ("unbound","head-unbound","gate_fail","head_unbound {{phase}}"),
         ("void","fb-void","void","{{void_sig}}"),
         ("edited","fb-edited","gate_fail","plan_edited"),
         ("touched","fb-touched","gate_fail","plan_touched"),
         ("stuck","fb-stuck","gate_fail","no_step_ticked"),
         ("noop","fb-noop","gate_fail","ticks_without_work")]
# A routed error leaves its message only in the node's execution record (the trace); the
# strike names the origin, and the gate variables are cleared so no later outcome reports an
# older attempt's gates as this one's.
CLEARG=[("g_mode","set","{{g_mode_next}}"),("g_verdict","set","error"),("g_judge","set",False),("g_failed","set","(gates errored: see the trace of {{g_mode_next}})"),
        ("g_new","set",""),("g_head","set",""),("g_evidence","set","")]
tf("gates-error","Feedback: the gates could not run on the pass",[("feedback","set","The gates refused or failed to judge your last pass (exit status, not a test failure): commonly uncommitted changes or a branch that no longer descends from its base. Commit everything and only add commits on top of the branch.")]+CLEARG)
tf("plancheck-error","Feedback: the plan check could not read the pass",[("feedback","set","The plan check could not read your last pass: the plan file was removed or turned into something else, a changed path holds a control character, or the branch history was rewritten. Keep the plan file, use plain path names, and only add commits.")])
tf("head-unbound","Feedback: HEAD moved after the gates",[("feedback","set","HEAD moved between the gates and the checks that follow them. Nothing may commit while the gates run; leave no process running when your pass ends.")])
for k,fb,o,f in STRIKES:
    script("mark-"+k,"mark.sh",["--task","{{task_key}}","--outcome",o,"--failure",f],"Strike: "+k,60)
    tf("take-mark-"+k,"Mark result",[("m_action","set","{{mark-%s.action}}"%k),("m_doer","set","{{mark-%s.doer}}"%k)])
    e(fb,"mark-"+k); e("mark-"+k,"take-mark-"+k); e("take-mark-"+k,"after-strike")
cond("after-strike","Escalation",[("m_action","eq","stop","stop"),("m_action","eq","rescue","rescue"),("m_action","eq","retry","retry")],"bad")
GATEINFO=[("last_gates","set","{{g_mode}} at {{g_head}}: failed {{g_failed}}; new failures {{g_new}}; evidence {{g_evidence}}")]
end("end-stopped","the same failure recurred after the rescue doer's fix (a decision request)","stopped",[("detail","set","{{task_key}}: {{feedback}}")]+GATEINFO)
tf("set-rescue","Task on the rescue doer",[("last_rescue_task","set","{{task_key}}")])
tf("pre-retry","Retry the same task (pass counted)",[("passes","increment",1)])
e("after-strike","end-contract","bad"); e("after-strike","end-stopped","stop"); e("after-strike","set-rescue","rescue"); e("after-strike","pre-retry","retry")
e("set-rescue","pre-retry"); e("pre-retry","cap")

# ---------------- tamper (GPT; doers are DeepSeek or Claude)
cond("judge-needed","Tamper judge needed?",[("g_judge","eq",True,"judge"),("g_judge","eq",False,"clear")],"bad")
agent("tamper-judge","tamper-judge.md","ARB-judge-gpt","Tamper judge (GPT)",1800)
script("read-tamper","judge-verdict.sh",["--from","tamper-judge","--kind","tamper"],"Read the tamper rulings",60)
cond("tamper-valid","Rulings readable?",[("read-tamper.verdict","eq","ruled","ok")],"invalid")
end("end-tamper-invalid","the tamper judge gave no valid ruling","tamper_judge_invalid",[("detail","set","{{task_key}} at {{g_head}}")])
script("record-judge","gates.sh",["--init-key","init","--record-judge","--judge-key","read-tamper","--doer-family","{{doer_family}}","--judge-family","gpt"],"Record the tamper rulings",300)
cond("judge-ok","Tamper rulings",[("record-judge.sha","neq","{{g_head}}","unbound"),("record-judge.verdict","eq","pass","pass"),
    ("record-judge.void_reason","eq","rejected","void"),("record-judge.void_reason","eq","force_void","void")],"judge")
end("end-judge-fault","the tamper judge's rulings were incomplete or from the doer's family","tamper_judge_invalid",
    [("detail","set","{{task_key}} at {{g_head}}: {{record-judge.void_reason}}; evidence {{g_evidence}}")])
tf("fb-void","Feedback: tamper rulings",[("feedback","set","The tamper judge ruled a change in the last pass illegitimate; undo it or do the work another way. Findings: {{g_evidence}}/tamper/findings.json. Rulings: {{read-tamper.rulings}}"),("void_sig","set","tamper {{read-tamper.rulings}}")])
e("gates-ok","judge-needed","pass"); e("judge-needed","end-contract","bad"); e("judge-needed","tamper-judge","judge"); e("judge-needed","phase-route","clear")
e("tamper-judge","read-tamper"); e("read-tamper","tamper-valid"); e("tamper-valid","record-judge","ok"); e("tamper-valid","end-tamper-invalid","invalid")
e("record-judge","judge-ok"); e("judge-ok","phase-route","pass"); e("judge-ok","fb-void","void")
e("judge-ok","end-judge-fault","judge"); e("judge-ok","head-unbound","unbound")

# ---------------- acceptance: exact plan transitions from the accepted commit, at the gated HEAD
cond("phase-route","Which phase?",[("phase","eq","implement","implement")],"keep")
script("progress2","plan-progress.sh",["--init-key","init","--slice-key","slice","--since","{{accepted_sha}}","--task","{{task_index}}"],"Plan transitions of the pass",300,err="plancheck-error")
script("keep","plan-progress.sh",["--init-key","init","--slice-key","slice","--since","{{accepted_sha}}"],"Plan unchanged by the pass?",300,err="plancheck-error")
e("phase-route","progress2","implement"); e("phase-route","keep","keep")
tf("fb-edited","Feedback: the plan was edited",[("feedback","set","Your pass edited the plan file beyond the boxes of its steps. Restore it exactly; only step boxes may change. {{plan_detail}}")])
tf("ed-p2","Edit detail",[("plan_detail","set","{{progress2.detail}}")]); tf("ed-keep","Edit detail",[("plan_detail","set","{{keep.detail}}")])
e("ed-p2","fb-edited"); e("ed-keep","fb-edited")
tf("fb-touched","Feedback: steps changed out of turn",[("feedback","set","Your pass changed step boxes it may not change: ticked steps of another task, ticked a later step before an earlier open one, reopened a done step, or (after the plan was complete) changed any byte of the plan. Restore them; tick only the current task's steps, in order.")])
tf("fb-noop","Feedback: boxes ticked without work",[("feedback","set","Your last pass ticked steps of {{task_title}} but changed no file besides the plan. Ticking a box is not doing the step: do its work, with its test, and tick it in the same commit.")])
tf("fb-stuck","Feedback: nothing ticked",[("feedback","set","Your last pass passed its gates but ticked no step of {{task_title}}. Do the next unchecked step of that task and tick its box in the same commit.")])
cond("p2-route","Did the pass move its own task only?",[
    ("progress2.verdict","eq","edited","edited"),("progress2.head_sha","neq","{{g_head}}","unbound"),
    ("progress2.delta.reopened","gt",0,"touched"),("progress2.delta.newly_done_elsewhere","gt",0,"touched"),
    ("progress2.delta.in_order","eq",False,"touched"),("progress2.delta.box_edits_outside_task","gt",0,"touched"),("progress2.delta.newly_done_in_task","eq",0,"stuck"),
    ("progress2.delta.other_files_changed","eq",0,"noop")],"moved")
e("progress2","p2-route"); e("p2-route","ed-p2","edited"); e("p2-route","head-unbound","unbound")
e("p2-route","fb-touched","touched"); e("p2-route","fb-stuck","stuck"); e("p2-route","fb-noop","noop"); e("p2-route","p2-strict1","moved")
# Fail closed: the accept path needs each newer delta field present and clean (an older
# plan-progress.sh without them fails every numeric comparison above and would slip through).
STRICT=[("progress2.verdict","eq","ok","plan check verdict ok"),
        ("progress2.head_sha","eq","{{g_head}}","checked the gated commit"),
        ("progress2.delta.newly_done_in_task","gt",0,"steps of the task newly done"),
        ("progress2.delta.in_order","eq",True,"in order"),
        ("progress2.delta.reopened","eq",0,"nothing reopened"),
        ("progress2.delta.newly_done_elsewhere","eq",0,"nothing ticked elsewhere"),
        ("progress2.delta.box_edits_outside_task","eq",0,"no box edits outside the task"),
        ("progress2.delta.other_files_changed","gt",0,"work beside the ticks")]
for k,(f,op,v,lab) in enumerate(STRICT,1):
    cond(f"p2-strict{k}","Accept needs: "+lab,[(f,op,v,"ok")],"bad")
    e(f"p2-strict{k}", f"p2-strict{k+1}" if k<len(STRICT) else "p2-complete","ok"); e(f"p2-strict{k}","plancheck-error","bad")
cond("p2-complete","Accept needs: a completion flag",[("progress2.complete","eq",True,"ok"),("progress2.complete","eq",False,"ok")],"bad")
e("p2-complete","accept","ok"); e("p2-complete","plancheck-error","bad")
cond("keep-route","Plan untouched?",[("keep.verdict","eq","edited","edited"),("keep.verdict","neq","ok","bad"),("keep.head_sha","neq","{{g_head}}","unbound"),
    ("keep.delta.plan_blob_changed","eq",True,"touched"),("keep.delta.plan_blob_changed","eq",False,"ok")],"bad")
e("keep","keep-route"); e("keep-route","ed-keep","edited"); e("keep-route","head-unbound","unbound"); e("keep-route","fb-touched","touched")
e("keep-route","accept-keep","ok"); e("keep-route","plancheck-error","bad")

tf("accept","Pass accepted",[("accepted_sha","set","{{progress2.head_sha}}"),("feedback","set","")])
cond("task-finished","Task finished?",[("progress2.complete","eq",True,"done"),("progress2.complete","neq",False,"bad"),
    ("progress2.next_task.index","eq","{{task_index}}","more"),
    ("progress2.next_task.index","gt","{{task_index}}","done")],"bad")
script("mark-progress","mark.sh",["--task","{{task_key}}","--outcome","progress"],"Pass accepted, task continues",60)
script("mark-done","mark.sh",["--task","{{task_key}}","--outcome","done"],"Pass accepted, task done",60)
e("accept","task-finished"); e("task-finished","mark-progress","more"); e("task-finished","mark-done","done"); e("task-finished","end-contract","bad")
e("mark-progress","progress"); e("mark-done","progress")

# ---------------- final: full gates on the complete plan (no doer first), then harden by tier
tf("enter-final","Final check of the complete plan",[("phase","set","final"),("task_key","set","final"),("task_index","set",0),
    ("task_title","set","the full gates on the finished slice"),("task_instruction","set",FINAL)])
e("enter-final","gm-full")
tf("accept-keep","Pass accepted (plan unchanged)",[("accepted_sha","set","{{keep.head_sha}}"),("feedback","set","")])
cond("keep-phase","Final or harden?",[("phase","eq","harden","harden")],"final")
e("accept-keep","keep-phase")
script("mark-final","mark.sh",["--task","final","--outcome","done"],"Full gates pass",60)
cond("tier-route","Harden at R2/R3",[("tier","eq","R1","r1"),("tier","eq","R2","harden"),("tier","eq","R3","harden")],"bad")
tf("enter-harden","Harden pass (counted)",[("phase","set","harden"),("task_key","set","harden"),("task_index","set",0),
    ("task_title","set","the harden pass"),("task_instruction","set",HARDEN),("passes","increment",1)])
script("mark-harden","mark.sh",["--task","harden","--outcome","done"],"Harden pass accepted",60)
e("keep-phase","mark-final","final"); e("mark-final","tier-route"); e("tier-route","rounds","r1"); e("tier-route","enter-harden","harden"); e("tier-route","end-contract","bad")
e("enter-harden","cap"); e("keep-phase","mark-harden","harden"); e("mark-harden","rounds")

# ---------------- review rounds by tier, families, finalize, ARB-review (awaited, outside every loop)
cond("rounds","Review rounds by tier",[("tier","eq","R3","r3"),("tier","eq","R2","r2"),("tier","eq","R1","r1")],"bad")
# ARB-review counts review rounds; a fixer runs between two of them. Refinement by tier is
# that fix-and-review loop: 1, 2 or 3 fixer cycles at R1, R2, R3.
for t,n in (("r3",4),("r2",3),("r1",2)):
    tf("rounds-"+t,f"{n} review rounds ({n-1} fixer cycles)",[("review_rounds","set",n)])
    e("rounds","end-contract","bad"); e("rounds","rounds-"+t,t); e("rounds-"+t,"families")
cond("families","Families on the branch besides DeepSeek",[("rescued","eq","yes","claude"),("branch_families","eq","claude","claude")],"none")
tf("fam-claude","Branch families: claude",[("review_families","set","claude")])
tf("fam-none","Branch families: none",[("review_families","set","none")])
e("families","fam-claude","claude"); e("families","fam-none","none")
script("pre-final","plan-progress.sh",["--init-key","init","--slice-key","slice"],"HEAD before the push",300)
cond("pre-final-ok","HEAD is the accepted commit?",[("pre-final.verdict","neq","ok","bad"),("pre-final.complete","neq",True,"bad"),
    ("pre-final.head_sha","eq","{{accepted_sha}}","ok")],"drift")
end("end-final-drift","HEAD moved off the accepted commit before the push","head_drift",[("detail","set","HEAD {{pre-final.head_sha}}, accepted {{accepted_sha}}")])
script("finalize","finalize-pr.sh",["--init-key","init"],"Push and open the PR",600)
e("fam-claude","pre-final"); e("fam-none","pre-final"); e("pre-final","pre-final-ok")
e("pre-final-ok","finalize","ok"); e("pre-final-ok","end-final-drift","drift"); e("pre-final-ok","end-contract","bad")
node({"id":"review","type":"spawn_workflow","label":"ARB-review","config":{"childWorkflow":"ARB-review","spawnMode":"wait_for_child","inputs":{
    "repo_url":"{{repo_url}}","target":"{{target}}","slug":"{{slug}}","expected_head":"{{finalize.head_sha}}",
    "plan_file":"{{plan_file}}","plan_path":"{{plan_path}}",
    "plans_dir_path":"{{plans_dir_path}}",
    "tier":"{{tier}}","author_family":"deepseek","branch_families":"{{review_families}}","pr_title":"{{pr_title}}",
    "pr_body":"{{pr_body}}","gomodcache":"{{gomodcache}}","npmcache":"{{npmcache}}","max_rounds":"{{review_rounds}}"}}})
e("finalize","review")
cond("review-ok","Review outcome",[("review.childOutput.outcome","eq","approved","approved")],"other")
CHILD=[("pr_url","set","{{finalize.pr_url}}"),("child_instance","set","{{review.childInstanceId}}"),("child_state","set","{{review.childState}}"),
       ("child_output","set","{{review.childOutput}}")]
end("end-approved","PR approved by ARB-review","approved",CHILD)
end("end-review-other","ARB-review ended without approval","review_{{review.childOutput.outcome}}",CHILD)
end("end-review-failed","ARB-review failed","review_failed",CHILD)
e("review","review-ok","success"); e("review","end-review-failed","failure")
e("review-ok","end-approved","approved"); e("review-ok","end-review-other","other")

INPUTS=[
 {"name":"repo_url","type":"string","required":True,"default":"https://github.com/dbinky/arbitron.git","description":"clone URL"},
 {"name":"target","type":"string","required":True,"default":"main","description":"the branch the slice PRs into: main or the epic branch"},
 {"name":"slug","type":"string","required":True,"description":"slice label; the branch is arb/<slug>"},
 {"name":"plan_path","type":"string","required":True,"description":"the slice plan, relative to the repository root: committed on the target by ARB-epic and listed in its own scope_paths"},
 {"name":"plans_dir_path","type":"string","required":False,"default":"docs/plans","description":"directory (relative) holding the epic's other slice plans, for depends_on"},
 {"name":"branch_families","type":"string","required":True,"description":"families besides DeepSeek with commits already on arb/<slug>, from the books: none or claude (anything else stops the run)"},
 {"name":"pr_title","type":"string","required":True,"description":"PR title"},
 {"name":"pr_body","type":"string","required":False,"default":"","description":"PR body"},
 {"name":"gomodcache","type":"string","required":True,"description":"host Go module cache (read-only in gate containers)"},
 {"name":"npmcache","type":"string","required":True,"description":"host npm cache (read-only in gate containers)"},
 {"name":"max_passes","type":"number","required":False,"default":24,"description":"doer passes before the run stops"},
]
DESC=("One vertical slice (ARB design §9): slice-check and a GPT plan critic on the plan ARB-epic committed -> one task per pass "
      "(GLM doer (DeepSeek until 2026-12-09); plan-progress.sh picks the task; a pass is accepted only when its gates pass (all but wiring), GPT clears "
      "any tamper finding, and it newly ticked a step of its own task and changed no other box; strikes retry the same task from "
      "the last accepted commit, two move it to the Sonnet rescue, a repeat after rescue stops) -> full gates on the complete plan "
      "-> harden pass at R2/R3 -> finalize the PR -> ARB-review (awaited; tier floor and rounds by tier). A GAP:/DECISION: halts "
      "the slice only. Plan changes go back to ARB-epic, never rewritten here.")
m={"name":"ARB-slice","description":DESC,"gitVariable":"init.branch","inputs":INPUTS,"nodes":N,"edges":E}
ids=[n["id"] for n in N]; assert len(ids)==len(set(ids)), [i for i in ids if ids.count(i)>1]
for d in E: assert d["source"] in ids and d["target"] in ids, d
for n in N:
    eb=n.get("errorBehavior",{}).get("errorNodeId")
    assert not eb or eb in ids, eb
# The validator follows edges only, not errorBehavior routes: give each route an inert edge on a
# port no script emits (script nodes never set an output port; they take the unlabelled edge).
for n in N:
    eb=n.get("errorBehavior",{}).get("errorNodeId")
    if eb: E.append({"source":n["id"],"target":eb,"output":"error_route"})
adj={}
for d in E: adj.setdefault(d["source"],[]).append(d["target"])
seen={"init"}; q=["init"]
while q:
    for t in adj.get(q.pop(),[]):
        if t not in seen: seen.add(t); q.append(t)
print("unreachable:",[i for i in ids if i not in seen])
for n in N:
    if n["type"] not in ("conditional","spawn_workflow") and any(d.get("output") for d in E if d["source"]==n["id"]):
        assert n.get("errorBehavior") and n["type"] in ("script","agent_call","llm_call"), n["id"]
        assert sum(1 for d in E if d["source"]==n["id"] and not d.get("output"))==1, n["id"]
src={d["source"] for d in E}
print("dead ends (non-end):",[i for i in ids if i not in src and not i.startswith("end-")])
json.dump(m,open(__file__.replace("gen.py","manifest.json"),"w"),indent=1)
print(len(N),"nodes",len(E),"edges")
