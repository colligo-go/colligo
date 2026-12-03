------------------------------- MODULE resume -------------------------------
EXTENDS Naturals, FiniteSets

CONSTANTS GroupCount, MaxFailures, MaxRestarts, Disabled
CONSTANTS Empty, NotWritten, Pending

Groups == 1..GroupCount
Content(g) == <<1, g>>
Contents == {Empty} \cup ({1} \X Groups)

VARIABLES cached, durable, diary, session, failures, restarts

vars == <<cached, durable, diary, session, failures, restarts>>

On(defence) == Disabled # defence

Idle == [phase |-> "down", cv |-> [g \in Groups |-> NotWritten], synced |-> {}]
Running == [Idle EXCEPT !.phase = "transfer"]

IsVerified(d, g) == d.groups[g] # Pending
WrittenInSession == {g \in Groups : session.cv[g] # NotWritten}

TypeOK ==
  /\ cached \in [Groups -> Contents]
  /\ durable \in [Groups -> Contents]
  /\ diary \in [groups : [Groups -> {Pending} \cup Contents]]
  /\ session \in [phase : {"down", "transfer"},
                  cv : [Groups -> {NotWritten} \cup Contents],
                  synced : SUBSET Groups]
  /\ failures \in 0..MaxFailures
  /\ restarts \in 0..MaxRestarts

Init ==
  /\ cached = [g \in Groups |-> Empty]
  /\ durable = cached
  /\ diary = [groups |-> [g \in Groups |-> Pending]]
  /\ session = Running
  /\ failures = 0
  /\ restarts = 0

ReceiveGroup(g) ==
  /\ session.phase = "transfer"
  /\ ~IsVerified(diary, g)
  /\ session.cv[g] = NotWritten
  /\ cached' = [cached EXCEPT ![g] = Content(g)]
  /\ session' = [session EXCEPT !.cv[g] = Content(g)]
  /\ UNCHANGED <<durable, diary, failures, restarts>>

FsyncPart ==
  /\ session.phase = "transfer"
  /\ cached # durable \/ WrittenInSession # session.synced
  /\ durable' = cached
  /\ session' = [session EXCEPT !.synced = WrittenInSession]
  /\ UNCHANGED <<cached, diary, failures, restarts>>

CommitGroup(g) ==
  /\ session.phase = "transfer"
  /\ session.cv[g] # NotWritten
  /\ ~IsVerified(diary, g)
  /\ On("FsyncBeforeVerified") => g \in session.synced
  /\ diary' = [diary EXCEPT !.groups[g] = session.cv[g]]
  /\ UNCHANGED <<cached, durable, session, failures, restarts>>

PowerLoss ==
  /\ failures < MaxFailures
  /\ \E reachedDisk \in [Groups -> BOOLEAN] :
       LET survivor == [g \in Groups |-> IF reachedDisk[g] THEN cached[g] ELSE durable[g]]
       IN  /\ cached' = survivor
           /\ durable' = survivor
  /\ session' = Idle
  /\ failures' = failures + 1
  /\ UNCHANGED <<diary, restarts>>

ProcessKilled ==
  /\ session.phase # "down"
  /\ failures < MaxFailures
  /\ session' = Idle
  /\ failures' = failures + 1
  /\ UNCHANGED <<cached, durable, diary, restarts>>

Restart ==
  /\ session.phase = "down"
  /\ restarts < MaxRestarts
  /\ session' = Running
  /\ restarts' = restarts + 1
  /\ UNCHANGED <<cached, durable, diary, failures>>

Finished ==
  \/ session.phase = "transfer" /\ \A g \in Groups : IsVerified(diary, g)
  \/ session.phase = "down" /\ restarts = MaxRestarts

Rest == Finished /\ UNCHANGED vars

Next ==
  \/ \E g \in Groups : ReceiveGroup(g) \/ CommitGroup(g)
  \/ FsyncPart
  \/ PowerLoss
  \/ ProcessKilled
  \/ Restart
  \/ Rest

Spec == Init /\ [][Next]_vars

VerifiedGroupsMatchDisk ==
  \A g \in Groups :
    IsVerified(diary, g) => /\ durable[g] = diary.groups[g]
                            /\ cached[g] = diary.groups[g]

=============================================================================
