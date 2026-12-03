------------------------------- MODULE resume -------------------------------
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS GroupCount, MaxFailures, MaxRestarts, MaxAttempts, Disabled
CONSTANTS Empty, Torn, NotWritten, Pending

Groups == 1..GroupCount
Versions == {1, 2}
DeclaredVersion == 1
NoValidator == 0
Content(v, g) == <<v, g>>
Contents == {Empty, Torn} \cup (Versions \X Groups)
SourceContent(v) == [g \in Groups |-> Content(v, g)]

Statuses ==
  {"pending", "queued", "downloading", "verifying", "validating", "done",
   "failed", "retrying", "abandoned", "invalid", "stale", "superseded",
   "adopted"}

Phases == {"down", "start", "reconcile", "transfer", "verify"}

VARIABLES source, cached, durable, diary, diaryDurable, session, failures,
          restarts, unseenDamage

diaries == <<diary, diaryDurable>>
budget == <<failures, restarts>>
vars == <<source, cached, durable, diary, diaryDurable, session, failures,
          restarts, unseenDamage>>

On(defence) == Disabled # defence

NoneWritten == [g \in Groups |-> NotWritten]
AllPending == [g \in Groups |-> Pending]
Idle == [phase |-> "down", etag |-> NoValidator, cv |-> NoneWritten, synced |-> {}]
AfterFailure == [session EXCEPT !.phase = "start", !.cv = NoneWritten, !.synced = {}]

Status(d) == IF d.events = <<>> THEN "pending" ELSE d.events[Len(d.events)][2]
Transition(d, to) == [d EXCEPT !.events = Append(@, <<Status(d), to>>)]
IsVerified(d, g) == d.groups[g] # Pending
WrittenInSession == {g \in Groups : session.cv[g] # NotWritten}

SafeOffset(d) ==
  [d EXCEPT !.groups = [g \in Groups |->
                          IF g \in session.synced /\ ~IsVerified(d, g)
                            THEN session.cv[g]
                            ELSE d.groups[g]],
            !.etag = session.etag]

Diaries ==
  [events : Seq(Statuses \X Statuses),
   groups : [Groups -> {Pending} \cup Contents],
   etag : {NoValidator} \cup Versions,
   attempts : 0..MaxAttempts]

TypeOK ==
  /\ source \in [version : Versions, declaresChecksum : BOOLEAN]
  /\ cached \in [Groups -> Contents]
  /\ durable \in [Groups -> Contents]
  /\ diary \in Diaries
  /\ diaryDurable \in Diaries
  /\ session \in [phase : Phases,
                  etag : {NoValidator} \cup Versions,
                  cv : [Groups -> {NotWritten} \cup Contents],
                  synced : SUBSET Groups]
  /\ failures \in 0..MaxFailures
  /\ restarts \in 0..MaxRestarts
  /\ unseenDamage \subseteq Groups

Init ==
  /\ source \in [version : {1}, declaresChecksum : BOOLEAN]
  /\ cached = [g \in Groups |-> Empty]
  /\ durable = cached
  /\ diary = [events |-> <<>>, groups |-> AllPending, etag |-> NoValidator,
              attempts |-> 0]
  /\ diaryDurable = diary
  /\ session = [Idle EXCEPT !.phase = "start"]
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

AtStart(statuses) ==
  /\ session.phase = "start"
  /\ Status(diary) \in statuses

Enqueue ==
  /\ AtStart({"pending"})
  /\ Commit(Transition(diary, "queued"))
  /\ UNCHANGED <<source, cached, durable, session, budget, unseenDamage>>

Begin ==
  /\ AtStart({"queued", "retrying"})
  /\ Commit(Transition(diary, "downloading"))
  /\ session' = [session EXCEPT !.phase = "reconcile"]
  /\ UNCHANGED <<source, cached, durable, budget, unseenDamage>>

ResumeDownload ==
  /\ AtStart({"downloading"})
  /\ session' = [session EXCEPT !.phase = "reconcile"]
  /\ UNCHANGED <<source, cached, durable, diaries, budget, unseenDamage>>

Retry ==
  /\ AtStart({"failed"})
  /\ diary.attempts < MaxAttempts
  /\ Commit([Transition(diary, "retrying") EXCEPT !.attempts = @ + 1])
  /\ UNCHANGED <<source, cached, durable, session, budget, unseenDamage>>

GiveUp ==
  /\ AtStart({"failed"})
  /\ diary.attempts = MaxAttempts
  /\ Commit(Transition(diary, "abandoned"))
  /\ UNCHANGED <<source, cached, durable, session, budget, unseenDamage>>

ResumeVerify ==
  /\ AtStart({"verifying"})
  /\ session' = [session EXCEPT !.phase = "verify"]
  /\ UNCHANGED <<source, cached, durable, diaries, budget, unseenDamage>>

Exit ==
  /\ AtStart({"validating", "superseded", "abandoned"})
  /\ session' = Idle
  /\ UNCHANGED <<source, cached, durable, diaries, budget, unseenDamage>>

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
              THEN UNCHANGED diaries
              ELSE CommitWithdrawal([diary EXCEPT !.groups = kept])
         /\ cached' = [g \in Groups |-> IF g <= safe THEN cached[g] ELSE Empty]
  /\ session' = [session EXCEPT !.phase = "transfer"]
  /\ unseenDamage' = {}
  /\ UNCHANGED <<source, durable, budget>>

Requestable(g) ==
  /\ session.phase = "transfer"
  /\ ~IsVerified(diary, g)
  /\ session.cv[g] = NotWritten

ValidatorMatches == session.etag \in {NoValidator, source.version}
SourceSwapped == ~ValidatorMatches

Write(g, c) ==
  /\ cached' = [cached EXCEPT ![g] = c]
  /\ session' = [session EXCEPT !.cv[g] = c,
                                !.etag = IF @ = NoValidator THEN source.version ELSE @]

Receive206(g) ==
  /\ Requestable(g)
  /\ ValidatorMatches
  /\ Write(g, Content(source.version, g))
  /\ UNCHANGED <<source, durable, diaries, budget, unseenDamage>>

ReceiveStaleValidator(g) ==
  /\ Requestable(g)
  /\ SourceSwapped
  /\ source.declaresChecksum
  /\ Write(g, Content(source.version, g))
  /\ UNCHANGED <<source, durable, diaries, budget, unseenDamage>>

ReceiveNewValidator(g) ==
  /\ Requestable(g)
  /\ SourceSwapped
  /\ IF On("SupersedeOnNewValidator")
       THEN /\ Commit(Transition(SafeOffset(diary), "superseded"))
            /\ session' = AfterFailure
            /\ UNCHANGED cached
       ELSE /\ Write(g, Content(source.version, g))
            /\ UNCHANGED diaries
  /\ UNCHANGED <<source, durable, budget, unseenDamage>>

ReceiveRangeIgnored(g) ==
  /\ Requestable(g)
  /\ ValidatorMatches
  /\ IF On("RejectRangeIgnored")
       THEN /\ Commit(Transition(SafeOffset(diary), "failed"))
            /\ session' = AfterFailure
            /\ UNCHANGED cached
       ELSE /\ Write(g, Content(source.version, 1))
            /\ UNCHANGED diaries
  /\ UNCHANGED <<source, durable, budget, unseenDamage>>

ReceiveNetworkError(g) ==
  /\ Requestable(g)
  /\ Commit(Transition(SafeOffset(diary), "failed"))
  /\ session' = AfterFailure
  /\ UNCHANGED <<source, cached, durable, budget, unseenDamage>>

WriteFailsNoSpace(g) ==
  /\ Requestable(g)
  /\ ValidatorMatches
  /\ failures < MaxFailures
  /\ cached' = [cached EXCEPT ![g] = Torn]
  /\ IF On("SafeOffsetBeforeENOSPC")
       THEN Commit(SafeOffset(diary))
       ELSE UNCHANGED diaries
  /\ session' = Idle
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, durable, restarts, unseenDamage>>

FsyncPart ==
  /\ session.phase = "transfer"
  /\ cached # durable \/ WrittenInSession # session.synced
  /\ durable' = cached
  /\ session' = [session EXCEPT !.synced = WrittenInSession]
  /\ UNCHANGED <<source, cached, diaries, budget, unseenDamage>>

FsyncFails ==
  /\ session.phase = "transfer"
  /\ cached # durable
  /\ failures < MaxFailures
  /\ \E reachedDisk \in [Groups -> BOOLEAN] :
       LET survivor == [g \in Groups |-> IF reachedDisk[g] THEN cached[g] ELSE durable[g]]
       IN  /\ cached' = survivor
           /\ durable' = survivor
  /\ IF On("AbortOnFsyncError")
       THEN /\ Commit(SafeOffset(diary))
            /\ session' = Idle
       ELSE UNCHANGED <<diaries, session>>
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, restarts, unseenDamage>>

CommitGroup(g) ==
  /\ session.phase = "transfer"
  /\ session.cv[g] # NotWritten
  /\ ~IsVerified(diary, g)
  /\ On("FsyncBeforeVerified") => g \in session.synced
  /\ Commit([diary EXCEPT !.groups[g] = session.cv[g], !.etag = session.etag])
  /\ UNCHANGED <<source, cached, durable, session, budget, unseenDamage>>

StartVerifying ==
  /\ session.phase = "transfer"
  /\ \A g \in Groups : IsVerified(diary, g)
  /\ Commit(Transition(diary, "verifying"))
  /\ session' = [session EXCEPT !.phase = "verify"]
  /\ UNCHANGED <<source, cached, durable, budget, unseenDamage>>

RootMatches(content, d) == \A g \in Groups : content[g] = d.groups[g]
ChecksumMatches(content, g) ==
  source.declaresChecksum => content[g] = Content(DeclaredVersion, g)

Verify ==
  /\ session.phase = "verify"
  /\ IF RootMatches(cached, diary) /\ \A g \in Groups : ChecksumMatches(cached, g)
       THEN /\ Commit(Transition(diary, "validating"))
            /\ session' = [session EXCEPT !.phase = "start"]
       ELSE /\ CommitWithdrawal([Transition(diary, "failed") EXCEPT !.groups = AllPending])
            /\ session' = AfterFailure
  /\ unseenDamage' = {}
  /\ UNCHANGED <<source, cached, durable, budget>>

SourceSwaps ==
  /\ source.version = 1
  /\ source' = [source EXCEPT !.version = 2]
  /\ UNCHANGED <<cached, durable, diaries, session, budget, unseenDamage>>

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
  /\ UNCHANGED <<source, restarts, unseenDamage>>

ProcessKilled ==
  /\ session.phase # "down"
  /\ failures < MaxFailures
  /\ session' = Idle
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, cached, durable, diaries, restarts, unseenDamage>>

PartDamaged(g) ==
  /\ session.phase = "down"
  /\ failures < MaxFailures
  /\ IsVerified(diary, g) \/ IsVerified(diaryDurable, g)
  /\ cached' = [cached EXCEPT ![g] = Torn]
  /\ durable' = [durable EXCEPT ![g] = Torn]
  /\ unseenDamage' = unseenDamage \cup {g}
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, diaries, session, restarts>>

Restart ==
  /\ session.phase = "down"
  /\ restarts < MaxRestarts
  /\ session' = [Idle EXCEPT !.phase = "start", !.etag = diary.etag]
  /\ restarts' = restarts + 1
  /\ UNCHANGED <<source, cached, durable, diaries, failures, unseenDamage>>

Finished == session.phase = "down" /\ restarts = MaxRestarts

Rest == Finished /\ UNCHANGED vars

Next ==
  \/ Enqueue \/ Begin \/ ResumeDownload \/ Retry \/ GiveUp \/ ResumeVerify \/ Exit
  \/ Reconcile
  \/ \E g \in Groups :
       \/ Receive206(g)
       \/ ReceiveStaleValidator(g)
       \/ ReceiveNewValidator(g)
       \/ ReceiveRangeIgnored(g)
       \/ ReceiveNetworkError(g)
       \/ WriteFailsNoSpace(g)
       \/ CommitGroup(g)
       \/ PartDamaged(g)
  \/ FsyncPart \/ FsyncFails
  \/ StartVerifying \/ Verify
  \/ SourceSwaps \/ PowerLoss \/ ProcessKilled \/ Restart
  \/ Rest

Spec == Init /\ [][Next]_vars

ClaimsHold(d, content) ==
  \A g \in Groups \ unseenDamage :
    IsVerified(d, g) => content[g] = d.groups[g]

VerifiedGroupsMatchDisk ==
  /\ ClaimsHold(diary, cached)
  /\ ClaimsHold(diary, durable)
  /\ ClaimsHold(diaryDurable, durable)

StatusSustained(d) ==
  /\ Status(d) \in {"verifying", "validating"} => \A g \in Groups : IsVerified(d, g)
  /\ Status(d) = "validating" =>
       \A g \in Groups \ unseenDamage : ChecksumMatches(durable, g)

DiaryClaimsSustained == StatusSustained(diary) /\ StatusSustained(diaryDurable)

SafeOffsetWrittenBeforeENOSPC ==
  [][\A g \in Groups :
       WriteFailsNoSpace(g) => \A s \in session.synced : IsVerified(diary', s)]_vars

=============================================================================
