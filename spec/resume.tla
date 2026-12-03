------------------------------- MODULE resume -------------------------------
EXTENDS Naturals, FiniteSets

CONSTANTS GroupCount, MaxFailures, MaxRestarts, Disabled
CONSTANTS Empty, Torn, NotWritten, Pending

Groups == 1..GroupCount
Content(g) == <<1, g>>
Contents == {Empty, Torn} \cup ({1} \X Groups)

VARIABLES cached, durable, diary, diaryDurable, session, failures, restarts,
          unseenDamage

vars == <<cached, durable, diary, diaryDurable, session, failures, restarts,
          unseenDamage>>

On(defence) == Disabled # defence

Idle == [phase |-> "down", cv |-> [g \in Groups |-> NotWritten], synced |-> {}]

IsVerified(d, g) == d.groups[g] # Pending
WrittenInSession == {g \in Groups : session.cv[g] # NotWritten}

Diaries == [groups : [Groups -> {Pending} \cup Contents]]

TypeOK ==
  /\ cached \in [Groups -> Contents]
  /\ durable \in [Groups -> Contents]
  /\ diary \in Diaries
  /\ diaryDurable \in Diaries
  /\ session \in [phase : {"down", "reconcile", "transfer"},
                  cv : [Groups -> {NotWritten} \cup Contents],
                  synced : SUBSET Groups]
  /\ failures \in 0..MaxFailures
  /\ restarts \in 0..MaxRestarts
  /\ unseenDamage \subseteq Groups

Init ==
  /\ cached = [g \in Groups |-> Empty]
  /\ durable = cached
  /\ diary = [groups |-> [g \in Groups |-> Pending]]
  /\ diaryDurable = diary
  /\ session = [Idle EXCEPT !.phase = "reconcile"]
  /\ failures = 0
  /\ restarts = 0
  /\ unseenDamage = {}

Commit(d) ==
  /\ diary' = d
  /\ UNCHANGED diaryDurable

CommitDurably(d) ==
  /\ diary' = d
  /\ diaryDurable' = d

CommitWithdrawal(d) ==
  IF On("DurableWithdrawal") THEN CommitDurably(d) ELSE Commit(d)

Trusted(g) ==
  IF On("ReconcileAgainstDisk")
    THEN IsVerified(diary, g) /\ cached[g] = diary.groups[g]
    ELSE IsVerified(diary, g)

SafePoint ==
  CHOOSE k \in 0..GroupCount :
    /\ \A g \in 1..k : Trusted(g)
    /\ k < GroupCount => ~Trusted(k + 1)

Reconcile ==
  /\ session.phase = "reconcile"
  /\ LET safe == SafePoint
         kept == [g \in Groups |-> IF g <= safe THEN diary.groups[g] ELSE Pending]
     IN  /\ IF kept = diary.groups
              THEN UNCHANGED <<diary, diaryDurable>>
              ELSE CommitWithdrawal([diary EXCEPT !.groups = kept])
         /\ cached' = [g \in Groups |-> IF g <= safe THEN cached[g] ELSE Empty]
  /\ session' = [session EXCEPT !.phase = "transfer"]
  /\ unseenDamage' = {}
  /\ UNCHANGED <<durable, failures, restarts>>

ReceiveGroup(g) ==
  /\ session.phase = "transfer"
  /\ ~IsVerified(diary, g)
  /\ session.cv[g] = NotWritten
  /\ cached' = [cached EXCEPT ![g] = Content(g)]
  /\ session' = [session EXCEPT !.cv[g] = Content(g)]
  /\ UNCHANGED <<durable, diary, diaryDurable, failures, restarts, unseenDamage>>

FsyncPart ==
  /\ session.phase = "transfer"
  /\ cached # durable \/ WrittenInSession # session.synced
  /\ durable' = cached
  /\ session' = [session EXCEPT !.synced = WrittenInSession]
  /\ UNCHANGED <<cached, diary, diaryDurable, failures, restarts, unseenDamage>>

CommitGroup(g) ==
  /\ session.phase = "transfer"
  /\ session.cv[g] # NotWritten
  /\ ~IsVerified(diary, g)
  /\ On("FsyncBeforeVerified") => g \in session.synced
  /\ Commit([diary EXCEPT !.groups[g] = session.cv[g]])
  /\ UNCHANGED <<cached, durable, session, failures, restarts, unseenDamage>>

PowerLoss ==
  /\ failures < MaxFailures
  /\ \E reachedDisk \in [Groups -> BOOLEAN], diaryReachedDisk \in BOOLEAN :
       LET survivor == [g \in Groups |-> IF reachedDisk[g] THEN cached[g] ELSE durable[g]]
           diarySurvivor == IF diaryReachedDisk THEN diary ELSE diaryDurable
       IN  /\ cached' = survivor
           /\ durable' = survivor
           /\ diary' = diarySurvivor
           /\ diaryDurable' = diarySurvivor
  /\ session' = Idle
  /\ failures' = failures + 1
  /\ UNCHANGED <<restarts, unseenDamage>>

ProcessKilled ==
  /\ session.phase # "down"
  /\ failures < MaxFailures
  /\ session' = Idle
  /\ failures' = failures + 1
  /\ UNCHANGED <<cached, durable, diary, diaryDurable, restarts, unseenDamage>>

PartDamaged(g) ==
  /\ session.phase = "down"
  /\ failures < MaxFailures
  /\ IsVerified(diary, g) \/ IsVerified(diaryDurable, g)
  /\ cached' = [cached EXCEPT ![g] = Torn]
  /\ durable' = [durable EXCEPT ![g] = Torn]
  /\ unseenDamage' = unseenDamage \cup {g}
  /\ failures' = failures + 1
  /\ UNCHANGED <<diary, diaryDurable, session, restarts>>

Restart ==
  /\ session.phase = "down"
  /\ restarts < MaxRestarts
  /\ session' = [Idle EXCEPT !.phase = "reconcile"]
  /\ restarts' = restarts + 1
  /\ UNCHANGED <<cached, durable, diary, diaryDurable, failures, unseenDamage>>

Finished ==
  \/ session.phase = "transfer" /\ \A g \in Groups : IsVerified(diary, g)
  \/ session.phase = "down" /\ restarts = MaxRestarts

Rest == Finished /\ UNCHANGED vars

Next ==
  \/ Reconcile
  \/ \E g \in Groups : ReceiveGroup(g) \/ CommitGroup(g) \/ PartDamaged(g)
  \/ FsyncPart
  \/ PowerLoss
  \/ ProcessKilled
  \/ Restart
  \/ Rest

Spec == Init /\ [][Next]_vars

ClaimsHold(d, content) ==
  \A g \in Groups \ unseenDamage :
    IsVerified(d, g) => content[g] = d.groups[g]

VerifiedGroupsMatchDisk ==
  /\ ClaimsHold(diary, cached)
  /\ ClaimsHold(diary, durable)
  /\ ClaimsHold(diaryDurable, durable)

=============================================================================
