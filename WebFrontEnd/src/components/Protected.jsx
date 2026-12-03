import {Navigate,useLocation} from "react-router-dom";
import {useStore} from "../store.jsx";
export default function Protected({children}){const {user}=useStore();const loc=useLocation();return user?children:<Navigate to="/login" replace state={{from:loc.pathname}}/>}
