import hashlib
import json
import subprocess
import sys
from pathlib import Path
sys.path.insert(0,str(Path(__file__).parent))
import score

def test_pinned_upstream_provenance_and_calibration():
 provenance=json.loads((score.UPSTREAM/"PROVENANCE.json").read_text())
 assert score.COMMIT==provenance["commit"]=="d4131b30243dfa05e70180b5eedde742103f1d73"
 assert provenance["repository"]=="https://github.com/xqy2006/ModelTrace"
 assert provenance["license"]=="MIT"
 for name,expected in provenance["files"].items():
  assert hashlib.sha256((score.UPSTREAM/name).read_bytes()).hexdigest()==expected
 assert score.BANK_SHA256=="e514c76928ea38d23bc0f14d3935f23c97b1efb6d96b18a19bdc88ad2d830536"
 assert len(score.MODELS)==17
 assert "gpt-6-astra" in score.MODELS and "claude-sonnet-5-5" in score.MODELS
 assert score.BANK["robust"]["model_order"]==list(score.MODELS)
 assert score.BANK["robust"]["training_rows"]==612
 calibration=score.BANK["calibration"]["3"]
 assert calibration["cv_samples"]==204 and calibration["cv_correct"]==204
 assert calibration["fallback"] is False
 assert score.handle({"op":"models"})["algorithm_commit"]==provenance["commit"]

def batch():
 return [{"challenge_id":f"id-{i}","expected_count":300,"text":" ".join(str((i*37+j*11)%355+1) for j in range(300)),"complete":True,"error":""} for i in range(3)]

def test_parity_and_exact_comparison():
 outputs=batch(); reference=score.fingerprint.analyze_global_outputs(outputs,score.BANK)
 for expected in [reference["prediction"],next(m for m in score.MODELS if m!=reference["prediction"])]:
  r=score.handle({"op":"score","expected_model":expected,"outputs":outputs})
  assert r["attributed_model"]==reference["prediction"]
  assert r["probability"]==reference["probability"]
  assert r["status"]==("consistent" if expected==reference["prediction"] else "mismatch")
  assert "text" not in r

def test_challenges():
 r=score.handle({"op":"challenges"});assert len(r["challenges"])==3
 assert len({c["id"] for c in r["challenges"]})==3
 assert all(292<=c["expected_count"]<=332 for c in r["challenges"])

def test_invalid_results_never_pause():
 for key,value in [("complete",False),("error","synthetic"),("text","1 2"),("text","-3 "+"1 "*300),("text","999 "+"1 "*300)]:
  outputs=batch();outputs[0][key]=value
  assert score.handle({"op":"score","expected_model":score.MODELS[0],"outputs":outputs})["status"]=="inconclusive"
 assert score.handle({"op":"score","expected_model":"gpt-6-astra-excel","outputs":batch()})["status"]=="inconclusive"
 outputs=batch();outputs[1]["challenge_id"]=outputs[0]["challenge_id"]
 assert score.handle({"op":"score","expected_model":score.MODELS[0],"outputs":outputs})["status"]=="inconclusive"

def test_explicit_threshold():
 assert score.handle({"op":"score","expected_model":score.MODELS[0],"outputs":batch(),"min_probability":1})["status"]=="inconclusive"

def test_only_complete_pure_numeric_sequences_are_accepted():
 for text in ["1 "*299,"1 "*301,"Numbers: "+"1 "*300,"["+"1,"*299+"1","1.5 "+"1 "*299,"-1 "+"1 "*299]:
  outputs=batch();outputs[0]["text"]=text
  assert score.handle({"op":"score","expected_model":score.MODELS[0],"outputs":outputs})["status"]=="inconclusive"
 for text in [",".join(["1"]*300),"、".join(["1"]*300),"；".join(["1"]*300),"\n".join(["1"]*300),"["+",".join(["1"]*300)+"]","```json\n["+",".join(["1"]*300)+"]\n```"]:
  outputs=batch();outputs[0]["text"]=text
  assert score.handle({"op":"score","expected_model":score.MODELS[0],"outputs":outputs})["used_outputs"]==3

def test_numeric_deviations_keep_exact_upstream_ranking_without_actionable_status():
 cases=["1 "*299,"1 "*301,"1 "*299+"356","1 "*298+"0 356"]
 for text in cases:
  outputs=batch();outputs[1]["text"]=text
  reference=score.fingerprint.analyze_global_outputs(outputs,score.BANK)
  # Even when top1 equals the expected model, imperfect counting must not
  # become either positive identity evidence or an automatic-pause signal.
  for expected in [reference["prediction"],next(m for m in score.MODELS if m!=reference["prediction"])]:
   result=score.handle({"op":"score","expected_model":expected,"outputs":outputs})
   assert result["status"]=="inconclusive" and result["reason"]=="sample_quality_deviation"
   assert result["used_outputs"]==3
   assert result["attributed_model"]==reference["prediction"]
   assert result["results"]==[{"model":r["model"],"probability":r["probability"]} for r in reference["results"]]
   assert result["probability"]==reference["probability"]
   assert result["expected_probability"]==next(r["probability"] for r in reference["results"] if r["model"]==expected)
   assert result["calibration"]==reference["calibration"]
   diagnostic=result["diagnostics"][1]
   assert diagnostic["received_numbers"]==len(text.split())
   assert diagnostic["parsed_numbers"]==len(score.fingerprint.parse_numbers(text))
   assert diagnostic["discarded_out_of_range"]==len(text.split())-len(score.fingerprint.parse_numbers(text))
   assert diagnostic["count_difference"]==len(text.split())-300
   assert diagnostic["minimum_numbers"]==165 and diagnostic["accepted"] is True
   assert diagnostic["warnings"]
   assert text not in json.dumps(result)

def test_insufficient_and_malformed_outputs_have_no_reference_ranking():
 # At the original 55% boundary a complete numeric response can be ranked;
 # below it one bad sample must not silently become a one/two-query score.
 outputs=batch();outputs[0]["text"]="1 "*165
 result=score.handle({"op":"score","expected_model":"gpt-6-astra","outputs":outputs})
 assert result["used_outputs"]==3 and result["reason"]=="sample_quality_deviation"
 for text in ["1 "*164,"1 "*164+"356", "356 "*300,"Numbers: "+"1 "*300,"["+"1,"*299+"1","1.5 "+"1 "*299,"-1 "+"1 "*299,"```json\n"+"1 "*300]:
  outputs=batch();outputs[0]["text"]=text
  result=score.handle({"op":"score","expected_model":"gpt-6-astra","outputs":outputs})
  assert result["status"]=="inconclusive" and result["used_outputs"]==0
  assert "results" not in result and "attributed_model" not in result
 for key,value in [("complete",False),("error","synthetic-error")]:
  outputs=batch();outputs[0]["text"]="1 "*299;outputs[0][key]=value
  result=score.handle({"op":"score","expected_model":"gpt-6-astra","outputs":outputs})
  assert result["reason"]=="probe_error_or_incomplete" and "results" not in result

def test_worker_does_not_echo_failed_output_or_input():
 marker="synthetic-private-value-do-not-echo"
 outputs=batch();outputs[0]["text"]=marker;outputs[0]["error"]=marker
 request={"op":"score","expected_model":"gpt-6-astra","outputs":outputs}
 result=score.handle(request)
 assert result["status"]=="inconclusive"
 assert marker not in json.dumps(result)
 process=subprocess.run([sys.executable,str(Path(score.__file__))],input=json.dumps(request),text=True,capture_output=True,check=True,timeout=15)
 assert json.loads(process.stdout)["status"]=="inconclusive"
 assert marker not in process.stdout and marker not in process.stderr
 process=subprocess.run([sys.executable,str(Path(score.__file__))],input=marker,text=True,capture_output=True,check=True,timeout=15)
 assert json.loads(process.stdout)["reason"]=="worker_input_or_scoring_error"
 assert marker not in process.stdout and marker not in process.stderr
