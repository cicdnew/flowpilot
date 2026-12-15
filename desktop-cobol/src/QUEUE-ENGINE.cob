       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPQUEUERESET.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       PROCEDURE DIVISION.
           MOVE 0 TO WS-TASK-COUNT
           MOVE 0 TO WS-M-ENQUEUED
           MOVE 0 TO WS-M-RUNNING
           MOVE 0 TO WS-M-COMPLETED
           MOVE 0 TO WS-M-FAILED
           MOVE 0 TO RETURN-CODE
           GOBACK.
       END PROGRAM FPQUEUERESET.

       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPQUEUEENQUEUE.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       LINKAGE SECTION.
       01  L-ID                     PIC X(48).
       01  L-NAME                   PIC X(64).
       01  L-URL                    PIC X(256).
       01  L-WAIT-SEL               PIC X(64).
       01  L-EXTRACT-SEL            PIC X(64).
       01  L-PRIORITY               PIC S9(9) COMP-5.
       PROCEDURE DIVISION USING L-ID L-NAME L-URL L-WAIT-SEL
                                L-EXTRACT-SEL L-PRIORITY.
           IF WS-TASK-COUNT >= 2048
               MOVE -1 TO RETURN-CODE
               GOBACK
           END-IF
           ADD 1 TO WS-TASK-COUNT
           ADD 1 TO WS-M-ENQUEUED
           MOVE L-ID          TO T-ID(WS-TASK-COUNT)
           MOVE L-NAME        TO T-NAME(WS-TASK-COUNT)
           MOVE L-URL         TO T-URL(WS-TASK-COUNT)
           MOVE L-WAIT-SEL    TO T-WAIT-SEL(WS-TASK-COUNT)
           MOVE L-EXTRACT-SEL TO T-EXTRACT-SEL(WS-TASK-COUNT)
           MOVE L-PRIORITY    TO T-PRIORITY(WS-TASK-COUNT)
           MOVE 0             TO T-STATUS(WS-TASK-COUNT)
           MOVE 0             TO T-PROXY-IDX(WS-TASK-COUNT)
           MOVE 0             TO T-PID(WS-TASK-COUNT)
           MOVE 0             TO T-LAUNCH-MS(WS-TASK-COUNT)
           MOVE 0             TO T-TOTAL-MS(WS-TASK-COUNT)
           MOVE SPACES        TO T-EXTRACTED(WS-TASK-COUNT)
           MOVE SPACES        TO T-ERROR(WS-TASK-COUNT)
           MOVE 0 TO RETURN-CODE
           GOBACK.
       END PROGRAM FPQUEUEENQUEUE.

       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPQUEUEDEQUEUE.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       77  I                        PIC S9(9) COMP-5.
       77  BEST-IDX                 PIC S9(9) COMP-5.
       77  BEST-PRI                 PIC S9(9) COMP-5.
       77  PX-RC                    PIC S9(9) COMP-5.
       77  LOC-PX-IDX               PIC S9(9) COMP-5.
       77  LOC-UNIQ                 PIC S9(9) COMP-5.
       LINKAGE SECTION.
       01  L-GEO                    PIC X(16).
       01  L-UNIQUE-MODE            PIC S9(9) COMP-5.
       01  L-OUT-TASK-IDX           PIC S9(9) COMP-5.
       01  L-OUT-PROXY-IDX          PIC S9(9) COMP-5.
       01  L-OUT-TASK-ID            PIC X(48).
       01  L-OUT-URL                PIC X(256).
       01  L-OUT-WAIT-SEL           PIC X(64).
       01  L-OUT-EXTRACT-SEL        PIC X(64).
       01  L-OUT-P-SERVER           PIC X(128).
       01  L-OUT-P-PROTO            PIC X(16).
       01  L-OUT-P-USER             PIC X(64).
       01  L-OUT-P-PASS             PIC X(64).
       PROCEDURE DIVISION USING L-GEO L-UNIQUE-MODE
                                L-OUT-TASK-IDX L-OUT-PROXY-IDX
                                L-OUT-TASK-ID L-OUT-URL L-OUT-WAIT-SEL
                                L-OUT-EXTRACT-SEL L-OUT-P-SERVER
                                L-OUT-P-PROTO L-OUT-P-USER L-OUT-P-PASS.
           MOVE 0 TO L-OUT-TASK-IDX L-OUT-PROXY-IDX
           MOVE SPACES TO L-OUT-TASK-ID L-OUT-URL L-OUT-WAIT-SEL
                          L-OUT-EXTRACT-SEL L-OUT-P-SERVER
                          L-OUT-P-PROTO L-OUT-P-USER L-OUT-P-PASS

           MOVE 0 TO BEST-IDX
           MOVE -999999 TO BEST-PRI
           PERFORM VARYING I FROM 1 BY 1 UNTIL I > WS-TASK-COUNT
               IF T-STATUS(I) = 0
                   IF T-PRIORITY(I) > BEST-PRI
                       MOVE T-PRIORITY(I) TO BEST-PRI
                       MOVE I TO BEST-IDX
                   END-IF
               END-IF
           END-PERFORM

           IF BEST-IDX = 0
               MOVE -1 TO RETURN-CODE
               GOBACK
           END-IF

           MOVE 0 TO LOC-PX-IDX
           IF WS-PROXY-COUNT > 0
               MOVE L-UNIQUE-MODE TO LOC-UNIQ
               CALL "FPPROXYRESERVE" USING
                   T-ID(BEST-IDX) L-GEO LOC-UNIQ
                   LOC-PX-IDX L-OUT-P-SERVER
                   L-OUT-P-PROTO L-OUT-P-USER L-OUT-P-PASS
                   RETURNING PX-RC
               IF PX-RC NOT = 0
                   MOVE -2 TO RETURN-CODE
                   GOBACK
               END-IF
           END-IF

           MOVE 1 TO T-STATUS(BEST-IDX)
           MOVE LOC-PX-IDX TO T-PROXY-IDX(BEST-IDX)
           ADD 1 TO WS-M-RUNNING

           MOVE BEST-IDX                TO L-OUT-TASK-IDX
           MOVE LOC-PX-IDX              TO L-OUT-PROXY-IDX
           MOVE T-ID(BEST-IDX)          TO L-OUT-TASK-ID
           MOVE T-URL(BEST-IDX)         TO L-OUT-URL
           MOVE T-WAIT-SEL(BEST-IDX)    TO L-OUT-WAIT-SEL
           MOVE T-EXTRACT-SEL(BEST-IDX) TO L-OUT-EXTRACT-SEL
           MOVE 0 TO RETURN-CODE
           GOBACK.
       END PROGRAM FPQUEUEDEQUEUE.

       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPQUEUECOMPLETE.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       77  LOC-PX                   PIC S9(9) COMP-5.
       LINKAGE SECTION.
       01  L-TASK-IDX               PIC S9(9) COMP-5.
       01  L-PROXY-IDX              PIC S9(9) COMP-5.
       01  L-OK                     PIC S9(9) COMP-5.
       01  L-PID                    PIC S9(9) COMP-5.
       01  L-LAUNCH-MS              PIC S9(9) COMP-5.
       01  L-TOTAL-MS               PIC S9(9) COMP-5.
       01  L-EXTRACTED              PIC X(256).
       01  L-ERR                    PIC X(256).
       PROCEDURE DIVISION USING L-TASK-IDX L-PROXY-IDX L-OK
                                L-PID L-LAUNCH-MS L-TOTAL-MS
                                L-EXTRACTED L-ERR.
           IF L-TASK-IDX >= 1 AND L-TASK-IDX <= WS-TASK-COUNT
               SUBTRACT 1 FROM WS-M-RUNNING
               IF L-OK NOT = 0
                   MOVE 2 TO T-STATUS(L-TASK-IDX)
                   ADD 1 TO WS-M-COMPLETED
               ELSE
                   MOVE 3 TO T-STATUS(L-TASK-IDX)
                   ADD 1 TO WS-M-FAILED
               END-IF
               MOVE L-PID       TO T-PID(L-TASK-IDX)
               MOVE L-LAUNCH-MS TO T-LAUNCH-MS(L-TASK-IDX)
               MOVE L-TOTAL-MS  TO T-TOTAL-MS(L-TASK-IDX)
               MOVE L-EXTRACTED TO T-EXTRACTED(L-TASK-IDX)
               MOVE L-ERR       TO T-ERROR(L-TASK-IDX)
           END-IF
           IF L-PROXY-IDX > 0
               MOVE L-PROXY-IDX TO LOC-PX
               CALL "FPPROXYRELEASE" USING LOC-PX
           END-IF
           MOVE 0 TO RETURN-CODE
           GOBACK.
       END PROGRAM FPQUEUECOMPLETE.
